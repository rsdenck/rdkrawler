package plugin

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/rsdenck/rdkrawler/internal/search"
)

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// stubPlugin writes the Python stub plugin into a temp dir and returns the
// command + args needed to run it. Tests are skipped when python3 is missing.
func stubPlugin(t *testing.T) (string, []string) {
	t.Helper()
	python, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not available; skipping plugin protocol test")
	}

	src, err := os.ReadFile(filepath.Join("testdata", "stub_plugin.py"))
	if err != nil {
		t.Fatalf("read stub plugin: %v", err)
	}
	dst := filepath.Join(t.TempDir(), "stub_plugin.py")
	if err := os.WriteFile(dst, src, 0o600); err != nil {
		t.Fatalf("write stub plugin: %v", err)
	}
	return python, []string{dst}
}

func TestLoadProviderPlugin(t *testing.T) {
	command, args := stubPlugin(t)
	manager := New(testLogger())
	defer func() { _ = manager.Close() }()

	spec := Spec{
		Name:    "stub-provider",
		Command: command,
		Args:    append(args, "--kind", "provider"),
		Kind:    KindProvider,
	}
	if err := manager.Load(context.Background(), spec); err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	providers := manager.Providers()
	provider, ok := providers["stub-provider"]
	if !ok {
		t.Fatalf("provider not registered; got %v", providers)
	}
	if provider.Name() != "stub-provider" {
		t.Errorf("provider name = %q", provider.Name())
	}

	results, err := provider.Search(context.Background(), search.Query{Terms: "golang", Limit: 5})
	if err != nil {
		t.Fatalf("Search() error: %v", err)
	}
	if len(results) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(results), results)
	}
	if results[0].URL != "https://example.com/a" || results[1].URL != "https://example.com/b" {
		t.Errorf("unexpected result URLs: %+v", results)
	}
	if results[0].Provider != "stub-provider" {
		t.Errorf("result provider = %q", results[0].Provider)
	}
	if results[0].Query != "golang" {
		t.Errorf("result query = %q", results[0].Query)
	}
}

func TestLoadExtractorPlugin(t *testing.T) {
	command, args := stubPlugin(t)
	manager := New(testLogger())
	defer func() { _ = manager.Close() }()

	spec := Spec{
		Name:    "stub-extractor",
		Command: command,
		Args:    append(args, "--kind", "extractor"),
		Kind:    KindExtractor,
	}
	if err := manager.Load(context.Background(), spec); err != nil {
		t.Fatalf("Load() error: %v", err)
	}

	extractors := manager.Extractors()
	if len(extractors) != 1 {
		t.Fatalf("got %d extractors, want 1", len(extractors))
	}

	full, err := extractors[0].ExtractFull(context.Background(), "https://example.com/", "<html></html>")
	if err != nil {
		t.Fatalf("ExtractFull() error: %v", err)
	}
	if full.Title != "Stub Title" || full.Description != "Stub Desc" {
		t.Errorf("unexpected extraction: %+v", full)
	}
	if full.Text != "stub extracted text" {
		t.Errorf("text = %q", full.Text)
	}
	if len(full.Links) != 1 || full.Links[0] != "https://example.com/x" {
		t.Errorf("links = %v", full.Links)
	}

	// The composed enricher should surface the same text.
	enricher := manager.Enricher()
	if !enricher.Enabled() {
		t.Fatal("composed enricher should be enabled")
	}
	text, err := enricher.Extract(context.Background(), "https://example.com/", "<html></html>")
	if err != nil {
		t.Fatalf("Enricher.Extract() error: %v", err)
	}
	if text != "stub extracted text" {
		t.Errorf("enricher text = %q", text)
	}
}

func TestLoadRejectsInvalidKind(t *testing.T) {
	manager := New(testLogger())
	defer func() { _ = manager.Close() }()
	err := manager.Load(context.Background(), Spec{Name: "x", Command: "true", Kind: "bogus"})
	if err == nil {
		t.Fatal("expected error for invalid kind")
	}
}

func TestLoadRejectsEmptyCommand(t *testing.T) {
	manager := New(testLogger())
	defer func() { _ = manager.Close() }()
	err := manager.Load(context.Background(), Spec{Name: "x", Kind: KindProvider})
	if err == nil {
		t.Fatal("expected error for empty command")
	}
}

func TestManagerClose(t *testing.T) {
	command, args := stubPlugin(t)
	manager := New(testLogger())
	spec := Spec{
		Name:    "stub-provider",
		Command: command,
		Args:    append(args, "--kind", "provider"),
		Kind:    KindProvider,
	}
	if err := manager.Load(context.Background(), spec); err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if err := manager.Close(); err != nil {
		t.Fatalf("Close() error: %v", err)
	}
	// Closing twice must be a no-op.
	if err := manager.Close(); err != nil {
		t.Fatalf("second Close() error: %v", err)
	}
	// After close the provider can no longer reach the process.
	provider := manager.Providers()["stub-provider"]
	if provider == nil {
		t.Fatal("provider should still be listed")
	}
	if _, err := provider.Search(context.Background(), search.Query{Terms: "x", Limit: 1}); err == nil {
		t.Error("expected error searching after Close")
	}
}
