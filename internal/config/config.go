// Package config loads, validates and writes rdkrawler configuration files.
//
// Precedence is: command line flags > RDK_* environment variables > config
// file > built-in defaults.
package config

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration is a time.Duration that (un)marshals as a human readable string
// such as "15s" instead of an integer number of nanoseconds.
type Duration struct {
	time.Duration
}

// UnmarshalYAML implements yaml.Unmarshaler.
func (d *Duration) UnmarshalYAML(value *yaml.Node) error {
	var raw string
	if err := value.Decode(&raw); err != nil {
		return fmt.Errorf("duration must be a string like \"15s\": %w", err)
	}
	parsed, err := time.ParseDuration(strings.TrimSpace(raw))
	if err != nil {
		return fmt.Errorf("invalid duration %q: %w", raw, err)
	}
	d.Duration = parsed
	return nil
}

// MarshalYAML implements yaml.Marshaler.
func (d Duration) MarshalYAML() (any, error) {
	duration := d.Duration
	return duration.String(), nil
}

// CrawlConfig configures the crawling engine and HTTP fetcher.
type CrawlConfig struct {
	MaxDepth          int      `yaml:"max_depth"`
	MaxPages          int      `yaml:"max_pages"`
	Concurrency       int      `yaml:"concurrency"`
	Timeout           Duration `yaml:"timeout"`
	UserAgent         string   `yaml:"user_agent"`
	ObeyRobots        bool     `yaml:"obey_robots"`
	RateLimitRPS      float64  `yaml:"rate_limit_rps"`
	Burst             int      `yaml:"burst"`
	Retries           int      `yaml:"retries"`
	RetryBackoff      Duration `yaml:"retry_backoff"`
	MaxBodyBytes      int64    `yaml:"max_body_bytes"`
	AllowPrivateIPs   bool     `yaml:"allow_private_ips"`
	IncludeSubdomains bool     `yaml:"include_subdomains"`
}

// StorageConfig configures the result store.
type StorageConfig struct {
	Type string `yaml:"type"`
	Path string `yaml:"path"`
}

// IndexConfig configures the full-text index. An empty path defaults to
// <storage.path>/index.db.
type IndexConfig struct {
	Enabled bool   `yaml:"enabled"`
	Path    string `yaml:"path"`
}

// APIConfig configures the HTTP API server.
type APIConfig struct {
	Addr              string   `yaml:"addr"`
	Token             string   `yaml:"token"`
	ReadTimeout       Duration `yaml:"read_timeout"`
	WriteTimeout      Duration `yaml:"write_timeout"`
	IdleTimeout       Duration `yaml:"idle_timeout"`
	MaxJobs           int      `yaml:"max_jobs"`
	MaxConcurrentJobs int      `yaml:"max_concurrent_jobs"`
}

// LoggingConfig configures structured logging.
type LoggingConfig struct {
	Level  string `yaml:"level"`
	Format string `yaml:"format"`
}

// SidecarConfig configures the optional Python extraction sidecar.
type SidecarConfig struct {
	Enabled bool   `yaml:"enabled"`
	URL     string `yaml:"url"`
}

// PluginConfig describes an out-of-process plugin loaded via the plugin
// manager. Plugins are external executables speaking the JSON-RPC stdio
// protocol (see internal/plugin).
type PluginConfig struct {
	Name    string            `yaml:"name"`
	Command string            `yaml:"command"`
	Args    []string          `yaml:"args,omitempty"`
	Kind    string            `yaml:"kind"`
	Env     map[string]string `yaml:"env,omitempty"`
}

// SearchConfig configures search providers and aggregation.
type SearchConfig struct {
	Providers    []string `yaml:"providers"`
	MaxResults   int      `yaml:"max_results"`
	Timeout      Duration `yaml:"timeout"`
	Region       string   `yaml:"region"`
	SafeSearch   bool     `yaml:"safe_search"`
	Retries      int      `yaml:"retries"`
	RateLimitRPS float64  `yaml:"rate_limit_rps"`
	UserAgent    string   `yaml:"user_agent"`
}

// Config is the root configuration document.
type Config struct {
	Crawl   CrawlConfig    `yaml:"crawl"`
	Search  SearchConfig   `yaml:"search"`
	Storage StorageConfig  `yaml:"storage"`
	Index   IndexConfig    `yaml:"index"`
	API     APIConfig      `yaml:"api"`
	Logging LoggingConfig  `yaml:"logging"`
	Sidecar SidecarConfig  `yaml:"sidecar"`
	Plugins []PluginConfig `yaml:"plugins,omitempty"`
}

// Default returns the built-in configuration.
func Default() *Config {
	return &Config{
		Crawl: CrawlConfig{
			MaxDepth:          1,
			MaxPages:          50,
			Concurrency:       4,
			Timeout:           Duration{15 * time.Second},
			UserAgent:         "rdkrawler/0.1 (+https://github.com/rsdenck/rdkrawler)",
			ObeyRobots:        true,
			RateLimitRPS:      2,
			Burst:             1,
			Retries:           2,
			RetryBackoff:      Duration{500 * time.Millisecond},
			MaxBodyBytes:      5 << 20,
			AllowPrivateIPs:   false,
			IncludeSubdomains: false,
		},
		Storage: StorageConfig{
			Type: "jsonl",
			Path: "./data",
		},
		Index: IndexConfig{
			Enabled: true,
			Path:    "",
		},
		API: APIConfig{
			Addr:              "127.0.0.1:8080",
			Token:             "",
			ReadTimeout:       Duration{10 * time.Second},
			WriteTimeout:      Duration{30 * time.Second},
			IdleTimeout:       Duration{60 * time.Second},
			MaxJobs:           100,
			MaxConcurrentJobs: 2,
		},
		Search: SearchConfig{
			Providers:    []string{"duckduckgo"},
			MaxResults:   10,
			Timeout:      Duration{15 * time.Second},
			Region:       "",
			SafeSearch:   true,
			Retries:      2,
			RateLimitRPS: 1,
			UserAgent:    "",
		},
		Logging: LoggingConfig{
			Level:  "info",
			Format: "text",
		},
		Sidecar: SidecarConfig{
			Enabled: false,
			URL:     "http://127.0.0.1:8765",
		},
	}
}

// Redacted returns a copy of the configuration that is safe to print: secrets
// such as the API token are replaced by a placeholder.
func (c *Config) Redacted() *Config {
	clone := *c
	if clone.API.Token != "" {
		clone.API.Token = "***"
	}
	return &clone
}

// ResolvePath returns the configuration file path to use. An explicit path is
// returned as-is; otherwise rdkrawler.yaml in the working directory is used
// when present, falling back to the user config directory.
func ResolvePath(explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}

	for _, name := range []string{"rdkrawler.yaml", "rdkrawler.yml"} {
		if info, err := os.Stat(name); err == nil && !info.IsDir() {
			return filepath.Abs(name)
		}
	}

	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("resolve user config dir: %w", err)
	}
	return filepath.Join(dir, "rdkrawler", "config.yaml"), nil
}

// Load reads the configuration from path (or the default location when path is
// empty), applies environment overrides and validates the result. A missing
// default file is not an error; a missing explicitly configured file is.
func Load(path string) (*Config, error) {
	resolved, err := ResolvePath(path)
	if err != nil {
		return nil, err
	}

	cfg := Default()
	if err := decodeFile(resolved, cfg, path != ""); err != nil {
		return nil, err
	}
	if err := applyEnv(cfg, os.LookupEnv); err != nil {
		return nil, err
	}
	if err := cfg.Validate(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func decodeFile(path string, cfg *Config, required bool) error {
	f, err := os.Open(path) // #nosec G304 -- path is user supplied configuration by design.
	if err != nil {
		if errors.Is(err, os.ErrNotExist) && !required {
			return nil
		}
		return fmt.Errorf("open config %s: %w", path, err)
	}
	defer func() { _ = f.Close() }()

	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(cfg); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("parse config %s: %w", path, err)
	}
	return nil
}

func applyEnv(cfg *Config, lookup func(string) (string, bool)) error {
	str := func(key string, dst *string) {
		if v, ok := lookup(key); ok {
			*dst = v
		}
	}
	boolean := func(key string, dst *bool) error {
		v, ok := lookup(key)
		if !ok {
			return nil
		}
		parsed, err := strconv.ParseBool(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("env %s: %w", key, err)
		}
		*dst = parsed
		return nil
	}
	integer := func(key string, dst *int) error {
		v, ok := lookup(key)
		if !ok {
			return nil
		}
		parsed, err := strconv.Atoi(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("env %s: %w", key, err)
		}
		*dst = parsed
		return nil
	}
	integer64 := func(key string, dst *int64) error {
		v, ok := lookup(key)
		if !ok {
			return nil
		}
		parsed, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		if err != nil {
			return fmt.Errorf("env %s: %w", key, err)
		}
		*dst = parsed
		return nil
	}
	float := func(key string, dst *float64) error {
		v, ok := lookup(key)
		if !ok {
			return nil
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		if err != nil {
			return fmt.Errorf("env %s: %w", key, err)
		}
		*dst = parsed
		return nil
	}
	duration := func(key string, dst *Duration) error {
		v, ok := lookup(key)
		if !ok {
			return nil
		}
		parsed, err := time.ParseDuration(strings.TrimSpace(v))
		if err != nil {
			return fmt.Errorf("env %s: %w", key, err)
		}
		dst.Duration = parsed
		return nil
	}

	str("RDK_STORAGE_TYPE", &cfg.Storage.Type)
	str("RDK_STORAGE_PATH", &cfg.Storage.Path)
	str("RDK_INDEX_PATH", &cfg.Index.Path)
	str("RDK_API_ADDR", &cfg.API.Addr)
	str("RDK_API_TOKEN", &cfg.API.Token)
	str("RDK_LOGGING_LEVEL", &cfg.Logging.Level)
	str("RDK_LOGGING_FORMAT", &cfg.Logging.Format)
	str("RDK_SIDECAR_URL", &cfg.Sidecar.URL)
	str("RDK_CRAWL_USER_AGENT", &cfg.Crawl.UserAgent)
	str("RDK_SEARCH_REGION", &cfg.Search.Region)
	str("RDK_SEARCH_USER_AGENT", &cfg.Search.UserAgent)

	if v, ok := lookup("RDK_SEARCH_PROVIDERS"); ok {
		cfg.Search.Providers = splitList(v)
	}

	for _, step := range []func() error{
		func() error { return integer("RDK_CRAWL_MAX_DEPTH", &cfg.Crawl.MaxDepth) },
		func() error { return integer("RDK_CRAWL_MAX_PAGES", &cfg.Crawl.MaxPages) },
		func() error { return integer("RDK_CRAWL_CONCURRENCY", &cfg.Crawl.Concurrency) },
		func() error { return integer("RDK_CRAWL_BURST", &cfg.Crawl.Burst) },
		func() error { return integer("RDK_CRAWL_RETRIES", &cfg.Crawl.Retries) },
		func() error { return integer64("RDK_CRAWL_MAX_BODY_BYTES", &cfg.Crawl.MaxBodyBytes) },
		func() error { return float("RDK_CRAWL_RATE_LIMIT_RPS", &cfg.Crawl.RateLimitRPS) },
		func() error { return duration("RDK_CRAWL_TIMEOUT", &cfg.Crawl.Timeout) },
		func() error { return duration("RDK_CRAWL_RETRY_BACKOFF", &cfg.Crawl.RetryBackoff) },
		func() error { return boolean("RDK_CRAWL_OBEY_ROBOTS", &cfg.Crawl.ObeyRobots) },
		func() error { return boolean("RDK_CRAWL_ALLOW_PRIVATE_IPS", &cfg.Crawl.AllowPrivateIPs) },
		func() error { return boolean("RDK_CRAWL_INCLUDE_SUBDOMAINS", &cfg.Crawl.IncludeSubdomains) },
		func() error { return boolean("RDK_SIDECAR_ENABLED", &cfg.Sidecar.Enabled) },
		func() error { return boolean("RDK_INDEX_ENABLED", &cfg.Index.Enabled) },
		func() error { return integer("RDK_SEARCH_MAX_RESULTS", &cfg.Search.MaxResults) },
		func() error { return integer("RDK_SEARCH_RETRIES", &cfg.Search.Retries) },
		func() error { return float("RDK_SEARCH_RATE_LIMIT_RPS", &cfg.Search.RateLimitRPS) },
		func() error { return duration("RDK_SEARCH_TIMEOUT", &cfg.Search.Timeout) },
		func() error { return boolean("RDK_SEARCH_SAFE_SEARCH", &cfg.Search.SafeSearch) },
		func() error { return duration("RDK_API_READ_TIMEOUT", &cfg.API.ReadTimeout) },
		func() error { return duration("RDK_API_WRITE_TIMEOUT", &cfg.API.WriteTimeout) },
		func() error { return duration("RDK_API_IDLE_TIMEOUT", &cfg.API.IdleTimeout) },
		func() error { return integer("RDK_API_MAX_JOBS", &cfg.API.MaxJobs) },
		func() error { return integer("RDK_API_MAX_CONCURRENT_JOBS", &cfg.API.MaxConcurrentJobs) },
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

func splitList(value string) []string {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

// Validate reports configuration values that cannot be used.
func (c *Config) Validate() error {
	var problems []string

	if c.Crawl.MaxDepth < 0 {
		problems = append(problems, "crawl.max_depth must be >= 0")
	}
	if c.Crawl.MaxPages <= 0 {
		problems = append(problems, "crawl.max_pages must be > 0")
	}
	if c.Crawl.Concurrency <= 0 || c.Crawl.Concurrency > 1024 {
		problems = append(problems, "crawl.concurrency must be between 1 and 1024")
	}
	if c.Crawl.Timeout.Duration <= 0 {
		problems = append(problems, "crawl.timeout must be > 0")
	}
	if c.Crawl.RateLimitRPS <= 0 {
		problems = append(problems, "crawl.rate_limit_rps must be > 0")
	}
	if c.Crawl.Burst <= 0 {
		problems = append(problems, "crawl.burst must be > 0")
	}
	if c.Crawl.Retries < 0 {
		problems = append(problems, "crawl.retries must be >= 0")
	}
	if c.Crawl.MaxBodyBytes <= 0 {
		problems = append(problems, "crawl.max_body_bytes must be > 0")
	}
	if c.Crawl.UserAgent == "" {
		problems = append(problems, "crawl.user_agent must not be empty")
	}
	if c.Storage.Path == "" {
		problems = append(problems, "storage.path must not be empty")
	}
	if len(c.Search.Providers) == 0 {
		problems = append(problems, "search.providers must contain at least one provider")
	}
	if c.Search.MaxResults <= 0 || c.Search.MaxResults > 100 {
		problems = append(problems, "search.max_results must be between 1 and 100")
	}
	if c.Search.Timeout.Duration <= 0 {
		problems = append(problems, "search.timeout must be > 0")
	}
	if c.Search.Retries < 0 {
		problems = append(problems, "search.retries must be >= 0")
	}
	if c.Search.RateLimitRPS <= 0 {
		problems = append(problems, "search.rate_limit_rps must be > 0")
	}
	if strings.TrimSpace(c.API.Addr) == "" {
		problems = append(problems, "api.addr must not be empty")
	}
	if c.API.ReadTimeout.Duration <= 0 {
		problems = append(problems, "api.read_timeout must be > 0")
	}
	if c.API.WriteTimeout.Duration <= 0 {
		problems = append(problems, "api.write_timeout must be > 0")
	}
	if c.API.IdleTimeout.Duration <= 0 {
		problems = append(problems, "api.idle_timeout must be > 0")
	}
	if c.API.MaxJobs <= 0 || c.API.MaxJobs > 10000 {
		problems = append(problems, "api.max_jobs must be between 1 and 10000")
	}
	if c.API.MaxConcurrentJobs <= 0 || c.API.MaxConcurrentJobs > 64 {
		problems = append(problems, "api.max_concurrent_jobs must be between 1 and 64")
	}
	for i, p := range c.Plugins {
		if strings.TrimSpace(p.Command) == "" {
			problems = append(problems, fmt.Sprintf("plugins[%d].command must not be empty", i))
		}
		switch strings.ToLower(strings.TrimSpace(p.Kind)) {
		case "provider", "extractor":
		default:
			problems = append(problems, fmt.Sprintf("plugins[%d].kind must be \"provider\" or \"extractor\"", i))
		}
	}
	switch strings.ToLower(c.Storage.Type) {
	case "", "jsonl":
	case "json":
		problems = append(problems, "storage.type \"json\" is not implemented yet; use \"jsonl\"")
	default:
		problems = append(problems, fmt.Sprintf("unsupported storage.type %q (supported: jsonl)", c.Storage.Type))
	}
	if len(problems) > 0 {
		return fmt.Errorf("invalid configuration:\n  - %s", strings.Join(problems, "\n  - "))
	}
	return nil
}

// WriteDefault writes the default configuration to path. Existing files are
// only overwritten when force is true.
func WriteDefault(path string, force bool) error {
	if !force {
		if _, err := os.Stat(path); err == nil {
			return fmt.Errorf("%s already exists (use --force to overwrite)", path)
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return fmt.Errorf("create config dir: %w", err)
	}
	body, err := yaml.Marshal(Default())
	if err != nil {
		return fmt.Errorf("marshal default config: %w", err)
	}
	content := append([]byte("# RDKrawler configuration\n# Precedence: flags > RDK_* env vars > this file > defaults.\n"), body...)
	if err := os.WriteFile(path, content, 0o600); err != nil {
		return fmt.Errorf("write config %s: %w", path, err)
	}
	return nil
}
