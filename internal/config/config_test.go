package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}
	return path
}

func TestLoadDefaultsAndOverrides(t *testing.T) {
	path := writeConfig(t, "crawl:\n  max_pages: 7\n  timeout: 3s\n")

	t.Setenv("RDK_CRAWL_CONCURRENCY", "9")
	t.Setenv("RDK_CRAWL_INCLUDE_SUBDOMAINS", "true")
	t.Setenv("RDK_INDEX_ENABLED", "false")
	t.Setenv("RDK_INDEX_PATH", "/tmp/custom-index.db")
	t.Setenv("RDK_API_ADDR", "127.0.0.1:9999")
	t.Setenv("RDK_API_TOKEN", "test-token")
	t.Setenv("RDK_API_MAX_JOBS", "7")
	t.Setenv("RDK_API_MAX_CONCURRENT_JOBS", "3")

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.Crawl.MaxPages != 7 {
		t.Errorf("MaxPages = %d, want 7", cfg.Crawl.MaxPages)
	}
	if cfg.Crawl.MaxDepth != 1 {
		t.Errorf("MaxDepth = %d, want the default 1", cfg.Crawl.MaxDepth)
	}
	if cfg.Crawl.Timeout.Duration != 3*time.Second {
		t.Errorf("Timeout = %v, want 3s", cfg.Crawl.Timeout.Duration)
	}
	if cfg.Crawl.Concurrency != 9 {
		t.Errorf("Concurrency = %d, want env override 9", cfg.Crawl.Concurrency)
	}
	if !cfg.Crawl.IncludeSubdomains {
		t.Error("IncludeSubdomains = false, want env override true")
	}
	if cfg.Storage.Type != "jsonl" {
		t.Errorf("Storage.Type = %q, want jsonl", cfg.Storage.Type)
	}
	if cfg.Index.Enabled {
		t.Error("Index.Enabled = true, want env override false")
	}
	if cfg.Index.Path != "/tmp/custom-index.db" {
		t.Errorf("Index.Path = %q, want env override", cfg.Index.Path)
	}
	if cfg.API.Addr != "127.0.0.1:9999" {
		t.Errorf("API.Addr = %q, want env override", cfg.API.Addr)
	}
	if cfg.API.Token != "test-token" {
		t.Errorf("API.Token = %q, want env override", cfg.API.Token)
	}
	if cfg.API.MaxJobs != 7 || cfg.API.MaxConcurrentJobs != 3 {
		t.Errorf("API jobs limits = %d/%d, want 7/3", cfg.API.MaxJobs, cfg.API.MaxConcurrentJobs)
	}
}

func TestLoadDefaultsWithoutFile(t *testing.T) {
	cfg, err := Load("")
	if err != nil {
		t.Fatalf("Load(\"\") error: %v", err)
	}
	if cfg.Crawl.MaxPages != 50 {
		t.Errorf("MaxPages = %d, want the default 50", cfg.Crawl.MaxPages)
	}
	if !cfg.Index.Enabled {
		t.Error("Index.Enabled = false, want the default true")
	}
	if cfg.Index.Path != "" {
		t.Errorf("Index.Path = %q, want the empty default", cfg.Index.Path)
	}
	if cfg.API.Addr != "127.0.0.1:8080" {
		t.Errorf("API.Addr = %q, want the loopback default", cfg.API.Addr)
	}
	if cfg.API.Token != "" {
		t.Errorf("API.Token = %q, want the empty default", cfg.API.Token)
	}
	if cfg.API.MaxJobs != 100 || cfg.API.MaxConcurrentJobs != 2 {
		t.Errorf("API jobs limits = %d/%d, want 100/2", cfg.API.MaxJobs, cfg.API.MaxConcurrentJobs)
	}
	if cfg.API.ReadTimeout.Duration != 10*time.Second ||
		cfg.API.WriteTimeout.Duration != 30*time.Second ||
		cfg.API.IdleTimeout.Duration != 60*time.Second {
		t.Errorf("API timeouts = %v/%v/%v", cfg.API.ReadTimeout.Duration, cfg.API.WriteTimeout.Duration, cfg.API.IdleTimeout.Duration)
	}
}

func TestRedactedMasksAPIToken(t *testing.T) {
	cfg := Default()
	cfg.API.Token = "super-secret"

	redacted := cfg.Redacted()
	if redacted.API.Token != "***" {
		t.Errorf("redacted token = %q, want ***", redacted.API.Token)
	}
	if cfg.API.Token != "super-secret" {
		t.Errorf("original token mutated to %q", cfg.API.Token)
	}

	cfg.API.Token = ""
	if got := cfg.Redacted().API.Token; got != "" {
		t.Errorf("empty token redacted to %q", got)
	}
}

func TestLoadMissingExplicitFile(t *testing.T) {
	_, err := Load(filepath.Join(t.TempDir(), "nope.yaml"))
	if err == nil {
		t.Fatal("expected an error for a missing explicit config file")
	}
}

func TestLoadRejectsUnknownFields(t *testing.T) {
	path := writeConfig(t, "crawl:\n  not_a_setting: 1\n")
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "not_a_setting") {
		t.Fatalf("Load() error = %v, want an unknown field error", err)
	}
}

func TestValidateRejectsBadValues(t *testing.T) {
	path := writeConfig(t, "crawl:\n  concurrency: 0\n  max_depth: -2\nlogging:\n  level: loud\n")
	cfg, err := Load(path)
	if err == nil {
		t.Fatalf("Load() = %+v, want a validation error", cfg)
	}
	for _, want := range []string{"concurrency", "max_depth"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestValidateRejectsBadAPIValues(t *testing.T) {
	cfg := Default()
	cfg.API.Addr = " "
	cfg.API.ReadTimeout = Duration{}
	cfg.API.WriteTimeout = Duration{}
	cfg.API.IdleTimeout = Duration{}
	cfg.API.MaxJobs = 0
	cfg.API.MaxConcurrentJobs = 0

	err := cfg.Validate()
	if err == nil {
		t.Fatal("expected validation errors")
	}
	for _, want := range []string{"api.addr", "api.read_timeout", "api.write_timeout", "api.idle_timeout", "api.max_jobs", "api.max_concurrent_jobs"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("error %q does not mention %q", err, want)
		}
	}
}

func TestValidatePluginConfig(t *testing.T) {
	cfg := Default()
	cfg.Plugins = []PluginConfig{{Name: "p", Command: "run", Kind: "provider"}}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("valid plugins rejected: %v", err)
	}

	cfg.Plugins = []PluginConfig{{Name: "p", Kind: "provider"}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "command") {
		t.Errorf("expected missing command error, got %v", err)
	}

	cfg.Plugins = []PluginConfig{{Name: "p", Command: "run", Kind: "bogus"}}
	if err := cfg.Validate(); err == nil || !strings.Contains(err.Error(), "kind") {
		t.Errorf("expected invalid kind error, got %v", err)
	}
}

func TestWriteDefault(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.yaml")

	if err := WriteDefault(path, false); err != nil {
		t.Fatalf("WriteDefault() error: %v", err)
	}
	if err := WriteDefault(path, false); err == nil {
		t.Fatal("expected an error when overwriting without --force")
	}
	if err := WriteDefault(path, true); err != nil {
		t.Fatalf("WriteDefault(force) error: %v", err)
	}

	cfg, err := Load(path)
	if err != nil {
		t.Fatalf("Load(written config) error: %v", err)
	}
	if cfg.Crawl.MaxPages != Default().Crawl.MaxPages {
		t.Errorf("MaxPages = %d, want %d", cfg.Crawl.MaxPages, Default().Crawl.MaxPages)
	}
}

func TestResolvePath(t *testing.T) {
	explicit := filepath.Join(t.TempDir(), "x.yaml")
	got, err := ResolvePath(explicit)
	if err != nil {
		t.Fatalf("ResolvePath() error: %v", err)
	}
	if got != explicit {
		t.Errorf("ResolvePath() = %q, want %q", got, explicit)
	}
}
