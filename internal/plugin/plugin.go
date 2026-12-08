// Package plugin implements an out-of-process plugin system. Plugins are
// external executables that speak a line-delimited JSON-RPC protocol over
// stdin/stdout, which keeps the system cross-platform (no go plugin / .so
// limitations) and lets plugins be written in any language.
//
// Two plugin kinds are supported:
//   - provider:  implements a search.Provider (methods: init, name, kind, search)
//   - extractor: implements crawl.FullEnricher (methods: init, name, kind, extract)
//
// Protocol (one JSON object per line):
//
//	client -> plugin: {"id":1,"method":"init","params":{"config":{...}}}
//	client -> plugin: {"id":2,"method":"search","params":{"terms":...,"limit":...,"region":...,"safe_search":...}}
//	client -> plugin: {"id":3,"method":"extract","params":{"page_url":...,"html":...}}
//	plugin -> client: {"id":1,"result":<any>}  or  {"id":1,"error":"message"}
package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/rsdenck/rdkrawler/internal/crawl"
	"github.com/rsdenck/rdkrawler/internal/extract"
	"github.com/rsdenck/rdkrawler/internal/search"
)

// Plugin kinds.
const (
	KindProvider  = "provider"
	KindExtractor = "extractor"
)

// Spec describes an out-of-process plugin to load.
type Spec struct {
	Name    string            `yaml:"name"`
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args,omitempty"`
	Kind    string            `yaml:"kind"`
	Env     map[string]string `yaml:"env,omitempty"`
}

// Manager loads and drives out-of-process plugins.
type Manager struct {
	logger *slog.Logger

	mu               sync.Mutex
	conns            []*pluginConn
	providerPlugins  map[string]search.Provider
	extractorPlugins []crawl.FullEnricher
	closed           bool
}

// New creates an empty plugin manager.
func New(logger *slog.Logger) *Manager {
	if logger == nil {
		logger = slog.Default()
	}
	return &Manager{
		logger:          logger,
		providerPlugins: make(map[string]search.Provider),
	}
}

// Load spawns the plugin process, performs the init/name/kind handshake and
// registers it. The provided context bounds the handshake and the lifetime of
// the process.
func (m *Manager) Load(ctx context.Context, spec Spec) error {
	if ctx == nil {
		ctx = context.Background()
	}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("plugin manager is closed")
	}
	m.mu.Unlock()

	switch spec.Kind {
	case KindProvider, KindExtractor:
	default:
		return fmt.Errorf("invalid plugin kind %q (supported: %s, %s)", spec.Kind, KindProvider, KindExtractor)
	}
	if strings.TrimSpace(spec.Command) == "" {
		return errors.New("plugin command must not be empty")
	}

	conn, err := startPlugin(ctx, spec, m.logger)
	if err != nil {
		return err
	}

	handshakeCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if _, err := conn.request(handshakeCtx, "init", map[string]any{"config": spec.Env}); err != nil {
		conn.kill()
		return fmt.Errorf("plugin %q init: %w", spec.Name, err)
	}

	name := spec.Name
	if raw, err := conn.request(handshakeCtx, "name", nil); err == nil {
		var n string
		if json.Unmarshal(raw, &n) == nil && strings.TrimSpace(n) != "" {
			name = strings.TrimSpace(n)
		}
	}
	kind := spec.Kind
	if raw, err := conn.request(handshakeCtx, "kind", nil); err == nil {
		var k string
		if json.Unmarshal(raw, &k) == nil && (k == KindProvider || k == KindExtractor) {
			kind = k
		}
	}
	if name == "" {
		name = spec.Name
	}
	if name == "" {
		conn.kill()
		return errors.New("plugin name must not be empty")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		conn.kill()
		return errors.New("plugin manager is closed")
	}
	m.conns = append(m.conns, conn)
	switch kind {
	case KindProvider:
		m.providerPlugins[name] = &providerPlugin{conn: conn, name: name, logger: m.logger}
	case KindExtractor:
		m.extractorPlugins = append(m.extractorPlugins, &extractorPlugin{conn: conn, name: name})
	}
	m.logger.Info("plugin loaded", "plugin", name, "kind", kind)
	return nil
}

// Providers returns the loaded search providers keyed by plugin name.
func (m *Manager) Providers() map[string]search.Provider {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]search.Provider, len(m.providerPlugins))
	for k, v := range m.providerPlugins {
		out[k] = v
	}
	return out
}

// Extractors returns the loaded extractor plugins.
func (m *Manager) Extractors() []crawl.FullEnricher {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]crawl.FullEnricher(nil), m.extractorPlugins...)
}

// Enricher returns a single enricher that composes every loaded extractor
// plugin. It implements both crawl.Enricher and crawl.FullEnricher.
func (m *Manager) Enricher() crawl.Enricher {
	return multiEnricher(m.Extractors())
}

// Close shuts down every plugin process.
func (m *Manager) Close() error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	m.closed = true
	conns := append([]*pluginConn(nil), m.conns...)
	m.mu.Unlock()

	var firstErr error
	for _, conn := range conns {
		if err := conn.shutdown(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

// ---- connection ----

type pluginResponse struct {
	result json.RawMessage
	err    error
}

type pluginConn struct {
	spec    Spec
	cmd     *exec.Cmd
	stdin   io.WriteCloser
	scanner *bufio.Scanner
	logger  *slog.Logger

	mu      sync.Mutex
	nextID  int
	pending map[int]chan pluginResponse

	done     chan struct{}
	readerWg sync.WaitGroup
}

func startPlugin(ctx context.Context, spec Spec, logger *slog.Logger) (*pluginConn, error) {
	// #nosec G204 -- plugin commands are explicitly configured by the operator in
	// the config file (trusted input), not derived from untrusted network data.
	cmd := exec.CommandContext(ctx, spec.Command, spec.Args...)
	if len(spec.Env) > 0 {
		env := os.Environ()
		for k, v := range spec.Env {
			env = append(env, k+"="+v)
		}
		cmd.Env = env
	}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("plugin %q stdin: %w", spec.Name, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, fmt.Errorf("plugin %q stdout: %w", spec.Name, err)
	}
	cmd.Stderr = io.Discard

	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("start plugin %q: %w", spec.Name, err)
	}

	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 1<<20), 1<<20)

	conn := &pluginConn{
		spec:    spec,
		cmd:     cmd,
		stdin:   stdin,
		scanner: scanner,
		logger:  logger,
		pending: make(map[int]chan pluginResponse),
		done:    make(chan struct{}),
	}
	conn.readerWg.Add(1)
	go conn.readLoop()
	return conn, nil
}

func (c *pluginConn) readLoop() {
	defer c.readerWg.Done()
	for c.scanner.Scan() {
		line := strings.TrimSpace(c.scanner.Text())
		if line == "" {
			continue
		}
		var msg struct {
			ID     int             `json:"id"`
			Result json.RawMessage `json:"result"`
			Error  string          `json:"error"`
		}
		if err := json.Unmarshal([]byte(line), &msg); err != nil {
			c.logger.Debug("plugin returned invalid JSON", "plugin", c.spec.Name, "error", err)
			continue
		}

		c.mu.Lock()
		ch, ok := c.pending[msg.ID]
		if ok {
			delete(c.pending, msg.ID)
		}
		c.mu.Unlock()
		if !ok {
			continue
		}
		if msg.Error != "" {
			ch <- pluginResponse{err: errors.New(msg.Error)}
		} else {
			ch <- pluginResponse{result: msg.Result}
		}
	}
	close(c.done)
}

func (c *pluginConn) request(ctx context.Context, method string, params any) (json.RawMessage, error) {
	body, err := json.Marshal(map[string]any{"id": 0, "method": method, "params": params})
	if err != nil {
		return nil, err
	}

	c.mu.Lock()
	id := c.nextID
	c.nextID++
	// Patch the id in the marshalled body without re-marshalling params.
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(body, &envelope); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	envelope["id"] = json.RawMessage(fmt.Sprintf("%d", id))
	body, err = json.Marshal(envelope)
	if err != nil {
		c.mu.Unlock()
		return nil, err
	}

	ch := make(chan pluginResponse, 1)
	c.pending[id] = ch
	if _, err := c.stdin.Write(append(body, '\n')); err != nil {
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, fmt.Errorf("plugin %q write: %w", c.spec.Name, err)
	}
	c.mu.Unlock()

	select {
	case resp := <-ch:
		return resp.result, resp.err
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, ctx.Err()
	case <-c.done:
		return nil, fmt.Errorf("plugin %q closed the connection", c.spec.Name)
	}
}

func (c *pluginConn) shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = c.request(ctx, "shutdown", nil)
	c.kill()
	return nil
}

func (c *pluginConn) kill() {
	_ = c.stdin.Close()
	if c.cmd.Process != nil {
		_ = c.cmd.Process.Kill()
	}
	_, _ = c.cmd.Process.Wait()
}

// ---- provider adapter ----

type providerPlugin struct {
	conn   *pluginConn
	name   string
	logger *slog.Logger
}

func (p *providerPlugin) Name() string { return p.name }

func (p *providerPlugin) Search(ctx context.Context, q search.Query) ([]search.Result, error) {
	raw, err := p.conn.request(ctx, "search", map[string]any{
		"terms":       q.Terms,
		"limit":       q.Limit,
		"region":      q.Region,
		"safe_search": q.SafeSearch,
	})
	if err != nil {
		return nil, err
	}

	var results []struct {
		Query     string `json:"query"`
		Rank      int    `json:"rank"`
		Title     string `json:"title"`
		URL       string `json:"url"`
		Snippet   string `json:"snippet"`
		FetchedAt string `json:"fetched_at"`
	}
	if err := json.Unmarshal(raw, &results); err != nil {
		return nil, fmt.Errorf("plugin %q search response: %w", p.name, err)
	}

	out := make([]search.Result, 0, len(results))
	for _, r := range results {
		fetchedAt := time.Now().UTC()
		if r.FetchedAt != "" {
			if t, parseErr := time.Parse(time.RFC3339, r.FetchedAt); parseErr == nil {
				fetchedAt = t
			}
		}
		out = append(out, search.Result{
			Provider:  p.name,
			Query:     r.Query,
			Rank:      r.Rank,
			Title:     r.Title,
			URL:       r.URL,
			Snippet:   r.Snippet,
			FetchedAt: fetchedAt,
		})
	}
	return out, nil
}

// ---- extractor adapter ----

type extractorPlugin struct {
	conn *pluginConn
	name string
}

func (e *extractorPlugin) Enabled() bool { return true }

func (e *extractorPlugin) Extract(ctx context.Context, pageURL, html string) (string, error) {
	full, err := e.ExtractFull(ctx, pageURL, html)
	if err != nil {
		return "", err
	}
	if full == nil {
		return "", nil
	}
	return full.Text, nil
}

func (e *extractorPlugin) ExtractFull(ctx context.Context, pageURL, html string) (*extract.Result, error) {
	raw, err := e.conn.request(ctx, "extract", map[string]any{
		"page_url": pageURL,
		"html":     html,
	})
	if err != nil {
		return nil, err
	}

	var res struct {
		Title       string            `json:"title"`
		Description string            `json:"description"`
		Text        string            `json:"text"`
		Metadata    map[string]string `json:"metadata"`
		Links       []string          `json:"links"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("plugin %q extract response: %w", e.name, err)
	}
	return &extract.Result{
		Title:       res.Title,
		Description: res.Description,
		Text:        res.Text,
		Metadata:    res.Metadata,
		Links:       res.Links,
	}, nil
}

// ---- composed enricher ----

type multiEnricher []crawl.FullEnricher

func (m multiEnricher) Enabled() bool { return len(m) > 0 }

func (m multiEnricher) Extract(ctx context.Context, pageURL, html string) (string, error) {
	full, err := m.ExtractFull(ctx, pageURL, html)
	if err != nil {
		return "", err
	}
	if full == nil {
		return "", nil
	}
	return full.Text, nil
}

func (m multiEnricher) ExtractFull(ctx context.Context, pageURL, html string) (*extract.Result, error) {
	for _, e := range m {
		full, err := e.ExtractFull(ctx, pageURL, html)
		if err != nil {
			continue
		}
		if full != nil {
			return full, nil
		}
	}
	return nil, nil
}

// NewChainEnricher composes several enrichers (e.g. the sidecar client and
// plugin extractors) into one. The first enricher that produces content wins,
// so the sidecar takes precedence over plugins when both are enabled.
func NewChainEnricher(enrichers ...crawl.Enricher) crawl.Enricher {
	chain := make(chainEnricher, 0, len(enrichers))
	for _, e := range enrichers {
		if e != nil {
			chain = append(chain, e)
		}
	}
	return chain
}

type chainEnricher []crawl.Enricher

func (c chainEnricher) Enabled() bool {
	for _, e := range c {
		if e.Enabled() {
			return true
		}
	}
	return false
}

func (c chainEnricher) Extract(ctx context.Context, pageURL, html string) (string, error) {
	full, err := c.ExtractFull(ctx, pageURL, html)
	if err != nil {
		return "", err
	}
	if full == nil {
		return "", nil
	}
	return full.Text, nil
}

func (c chainEnricher) ExtractFull(ctx context.Context, pageURL, html string) (*extract.Result, error) {
	for _, e := range c {
		if !e.Enabled() {
			continue
		}
		fullEnricher, ok := e.(crawl.FullEnricher)
		if !ok {
			// Legacy text-only enricher: fall back to Extract.
			text, err := e.Extract(ctx, pageURL, html)
			if err != nil || strings.TrimSpace(text) == "" {
				continue
			}
			return &extract.Result{Text: text}, nil
		}
		res, err := fullEnricher.ExtractFull(ctx, pageURL, html)
		if err != nil || res == nil {
			continue
		}
		if res.Text != "" || res.Title != "" || res.Description != "" {
			return res, nil
		}
	}
	return nil, nil
}
