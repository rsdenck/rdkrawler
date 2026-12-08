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
