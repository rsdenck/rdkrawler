package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/rsdenck/rdkrawler/internal/crawl"
	"github.com/rsdenck/rdkrawler/internal/fetcher"
	"github.com/rsdenck/rdkrawler/internal/index"
	"github.com/rsdenck/rdkrawler/internal/model"
	"github.com/rsdenck/rdkrawler/internal/sidecar"
	"github.com/rsdenck/rdkrawler/internal/urlx"
)

const (
	maxJobSeeds = 10
	maxJobDepth = 10
	maxJobPages = 500
)

// ErrJobLimit is returned when the job retention limit has been reached.
var ErrJobLimit = errors.New("job limit reached")

// ErrJobNotFound is returned when a job ID is unknown.
var ErrJobNotFound = errors.New("job not found")

// JobStatus is the lifecycle state of a crawl job.
type JobStatus string

// Job lifecycle statuses.
const (
	JobQueued    JobStatus = "queued"
	JobRunning   JobStatus = "running"
	JobSucceeded JobStatus = "succeeded"
	JobFailed    JobStatus = "failed"
	JobCanceled  JobStatus = "canceled"
)

// Job describes an asynchronous crawl job.
type Job struct {
	ID         string     `json:"id"`
	Status     JobStatus  `json:"status"`
	Seeds      []string   `json:"seeds"`
	Depth      int        `json:"depth"`
	MaxPages   int        `json:"max_pages"`
	CreatedAt  time.Time  `json:"created_at"`
	StartedAt  *time.Time `json:"started_at,omitempty"`
	FinishedAt *time.Time `json:"finished_at,omitempty"`
	Pages      int        `json:"pages"`
	Errors     int        `json:"errors"`
	Error      string     `json:"error,omitempty"`
}

type job struct {
	Job
	ctx    context.Context
	cancel context.CancelFunc
}

type jobManager struct {
	mu      sync.Mutex
	jobs    map[string]*job
	order   []string
	slots   chan struct{}
	wg      sync.WaitGroup
	ctx     context.Context
	server  *Server
	maxJobs int
}

func newJobManager(ctx context.Context, server *Server, maxJobs, maxConcurrent int) *jobManager {
	if maxJobs <= 0 {
		maxJobs = 100
	}
	if maxConcurrent <= 0 {
		maxConcurrent = 2
	}
	return &jobManager{
		jobs:    make(map[string]*job),
		slots:   make(chan struct{}, maxConcurrent),
		ctx:     ctx,
		server:  server,
		maxJobs: maxJobs,
	}
}

func (m *jobManager) create(seeds []string, depth, maxPages int) (Job, error) {
	id, err := newJobID()
	if err != nil {
		return Job{}, err
	}
	ctx, cancel := context.WithCancel(m.ctx)
	created := time.Now().UTC()
	j := &job{
		Job: Job{
			ID:        id,
			Status:    JobQueued,
			Seeds:     append([]string(nil), seeds...),
			Depth:     depth,
			MaxPages:  maxPages,
			CreatedAt: created,
		},
		ctx:    ctx,
		cancel: cancel,
	}

	m.mu.Lock()
	for m.jobs[j.ID] != nil {
		m.mu.Unlock()
		next, idErr := newJobID()
		if idErr != nil {
			cancel()
			return Job{}, idErr
		}
		id = next
		j.ID = id
		m.mu.Lock()
	}
	for len(m.jobs) >= m.maxJobs {
		if !m.evictFinishedLocked() {
			m.mu.Unlock()
			cancel()
			return Job{}, ErrJobLimit
		}
	}
	m.jobs[j.ID] = j
	m.order = append(m.order, j.ID)
	snapshot := m.snapshotLocked(j)
	m.mu.Unlock()

	m.wg.Add(1)
	go m.run(j)
	return snapshot, nil
}

func (m *jobManager) evictFinishedLocked() bool {
	for idx, id := range m.order {
		existing := m.jobs[id]
		if existing == nil {
			m.order = append(m.order[:idx], m.order[idx+1:]...)
			return true
		}
		switch existing.Status {
		case JobSucceeded, JobFailed, JobCanceled:
			delete(m.jobs, id)
			m.order = append(m.order[:idx], m.order[idx+1:]...)
			return true
		}
	}
	return false
}

func (m *jobManager) run(j *job) {
	defer m.wg.Done()
	defer func() {
		if recovered := recover(); recovered != nil {
			m.server.logger.Error("job panic", "job", j.ID, "error", recovered)
			m.finish(j, JobFailed, fmt.Sprintf("internal error: %v", recovered))
		}
	}()

	select {
	case m.slots <- struct{}{}:
		defer func() { <-m.slots }()
	case <-j.ctx.Done():
		m.finish(j, JobCanceled, "")
		return
	}

	started := time.Now().UTC()
	m.mu.Lock()
	j.Status = JobRunning
	j.StartedAt = &started
	m.mu.Unlock()

	crawler := m.server.newCrawler(j)
	records, err := crawler.Run(j.ctx, j.Seeds)

	m.mu.Lock()
	j.Pages = len(records)
	m.mu.Unlock()

	status := JobSucceeded
	message := ""
	if j.ctx.Err() != nil {
		status = JobCanceled
	} else if err != nil {
		status = JobFailed
		message = err.Error()
	}
	m.finish(j, status, message)
}

func (m *jobManager) finish(j *job, status JobStatus, message string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if j.Status == JobSucceeded || j.Status == JobFailed || j.Status == JobCanceled {
		return
	}
	finished := time.Now().UTC()
	j.Status = status
	j.FinishedAt = &finished
	if message != "" {
		j.Error = message
	}
	j.cancel()
}

func (m *jobManager) addError(j *job) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j.Errors++
}

func (m *jobManager) get(id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, ErrJobNotFound
	}
	return m.snapshotLocked(j), nil
}

func (m *jobManager) list() []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Job, 0, len(m.jobs))
	for idx := len(m.order) - 1; idx >= 0; idx-- {
		if j := m.jobs[m.order[idx]]; j != nil {
			out = append(out, m.snapshotLocked(j))
		}
	}
	return out
}

func (m *jobManager) cancel(id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	j, ok := m.jobs[id]
	if !ok {
		return Job{}, ErrJobNotFound
	}
	j.cancel()
	return m.snapshotLocked(j), nil
}

func (m *jobManager) close(ctx context.Context) error {
	m.mu.Lock()
	for _, j := range m.jobs {
		j.cancel()
	}
	m.mu.Unlock()

	done := make(chan struct{})
	go func() {
		m.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (m *jobManager) snapshotLocked(j *job) Job {
	snapshot := j.Job
	snapshot.Seeds = append([]string(nil), j.Seeds...)
	return snapshot
}

func (s *Server) newCrawler(j *job) *crawl.Crawler {
	crawlCfg := s.cfg.Crawl
	logger := s.logger.With("job", j.ID)
	httpClient := fetcher.New(fetcher.Config{
		UserAgent:       crawlCfg.UserAgent,
		Timeout:         crawlCfg.Timeout.Duration,
		MaxBodyBytes:    crawlCfg.MaxBodyBytes,
		RateLimitRPS:    crawlCfg.RateLimitRPS,
		Burst:           crawlCfg.Burst,
		Retries:         crawlCfg.Retries,
		RetryBackoff:    crawlCfg.RetryBackoff.Duration,
		ObeyRobots:      crawlCfg.ObeyRobots,
		AllowPrivateIPs: crawlCfg.AllowPrivateIPs,
		Logger:          logger,
	})

	return crawl.New(httpClient, crawl.Config{
		MaxDepth:          j.Depth,
		MaxPages:          j.MaxPages,
		Concurrency:       crawlCfg.Concurrency,
		IncludeSubdomains: crawlCfg.IncludeSubdomains,
		Logger:            logger,
		Enricher:          s.jobEnricher(logger),
		OnRecord: func(record model.Record) {
			if err := s.store.Save(record); err != nil {
				logger.Warn("store job record", "url", record.URL, "error", err)
			}
			if s.index != nil && index.Indexable(record) {
				if err := s.index.Add(j.ctx, index.DocumentFromRecord(record)); err != nil {
					logger.Warn("index job record", "url", record.URL, "error", err)
				}
			}
		},
		OnError: func(url string, err error) {
			s.jobs.addError(j)
			if errors.Is(err, fetcher.ErrRobotsDisallowed) {
				logger.Info("job robots.txt disallowed", "url", url)
				return
			}
			logger.Warn("job crawl error", "url", url, "error", err)
		},
	})
}

// jobEnricher returns the enricher used by crawl jobs: the injected one when
// present (CLI composes sidecar + plugin extractors), otherwise the default
// sidecar client.
func (s *Server) jobEnricher(logger *slog.Logger) crawl.Enricher {
	if s.enricher != nil {
		return s.enricher
	}
	return sidecar.New(s.cfg.Sidecar.URL, s.cfg.Sidecar.Enabled, logger)
}

type createJobRequest struct {
	URLs     []string `json:"urls"`
	Depth    *int     `json:"depth,omitempty"`
	MaxPages *int     `json:"max_pages,omitempty"`
}

type jobsResponse struct {
	Count int   `json:"count"`
	Jobs  []Job `json:"jobs"`
}

func (s *Server) handleJobsCreate(w http.ResponseWriter, r *http.Request) {
	var request createJobRequest
	if err := decodeJSON(w, r, &request); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if len(request.URLs) == 0 {
		writeError(w, http.StatusBadRequest, "urls must contain at least one URL")
		return
	}
	if len(request.URLs) > maxJobSeeds {
		writeError(w, http.StatusBadRequest, fmt.Sprintf("at most %d seed URLs are allowed", maxJobSeeds))
		return
	}

	seeds := make([]string, 0, len(request.URLs))
	for _, raw := range request.URLs {
		normalized, err := urlx.Normalize(raw)
		if err != nil {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("invalid url %q: %v", raw, err))
			return
		}
		seeds = append(seeds, normalized)
	}
	seeds = uniqueStrings(seeds)

	depth := s.cfg.Crawl.MaxDepth
	if depth > maxJobDepth {
		depth = maxJobDepth
	}
	if request.Depth != nil {
		if *request.Depth < 0 || *request.Depth > maxJobDepth {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("depth must be between 0 and %d", maxJobDepth))
			return
		}
		depth = *request.Depth
	}

	maxPages := s.cfg.Crawl.MaxPages
	if maxPages > maxJobPages {
		maxPages = maxJobPages
	}
	if request.MaxPages != nil {
		if *request.MaxPages < 1 || *request.MaxPages > maxJobPages {
			writeError(w, http.StatusBadRequest, fmt.Sprintf("max_pages must be between 1 and %d", maxJobPages))
			return
		}
		maxPages = *request.MaxPages
	}

	created, err := s.jobs.create(seeds, depth, maxPages)
	if err != nil {
		if errors.Is(err, ErrJobLimit) {
			w.Header().Set("Retry-After", "5")
			writeError(w, http.StatusTooManyRequests, "job limit reached; wait for jobs to finish or cancel one")
			return
		}
		s.logger.Error("create job failed", "error", err)
		writeError(w, http.StatusInternalServerError, "create job failed")
		return
	}

	w.Header().Set("Location", "/api/v1/jobs/"+created.ID)
	writeJSON(w, http.StatusAccepted, created)
}

func (s *Server) handleJobsList(w http.ResponseWriter, _ *http.Request) {
	jobs := s.jobs.list()
	writeJSON(w, http.StatusOK, jobsResponse{Count: len(jobs), Jobs: jobs})
}

func (s *Server) handleJobGet(w http.ResponseWriter, r *http.Request) {
	job, err := s.jobs.get(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrJobNotFound) {
			writeError(w, http.StatusNotFound, "job not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "read job failed")
		return
	}
	writeJSON(w, http.StatusOK, job)
}

func (s *Server) handleJobCancel(w http.ResponseWriter, r *http.Request) {
	job, err := s.jobs.cancel(r.PathValue("id"))
	if err != nil {
		if errors.Is(err, ErrJobNotFound) {
			writeError(w, http.StatusNotFound, "job not found")
			return
		}
		writeError(w, http.StatusInternalServerError, "cancel job failed")
		return
	}
	status := http.StatusOK
	if job.Status == JobQueued || job.Status == JobRunning {
		status = http.StatusAccepted
	}
	writeJSON(w, status, job)
}

func newJobID() (string, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return "", fmt.Errorf("generate job id: %w", err)
	}
	return hex.EncodeToString(buf[:]), nil
}
