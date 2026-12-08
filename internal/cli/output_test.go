package cli

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/rsdenck/rdkrawler/internal/model"
)

func TestWriteRecordsFormats(t *testing.T) {
	t.Parallel()

	records := []model.Record{
		{
			URL:         "https://example.com/a",
			FinalURL:    "https://example.com/a",
			StatusCode:  200,
			Depth:       0,
			Title:       "Example",
			ContentType: "text/html",
			Links:       []string{"https://example.com/b"},
		},
	}

	for _, format := range []string{"jsonl", "json", "csv", "table"} {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			if err := writeRecords(&out, "", format, records); err != nil {
				t.Fatalf("writeRecords(%s) error: %v", format, err)
			}
			if out.Len() == 0 {
				t.Fatalf("writeRecords(%s) produced no output", format)
			}
			if format == "csv" && !strings.Contains(out.String(), "final_url") {
				t.Errorf("csv output missing header: %q", out.String())
			}
			if format == "json" {
				var decoded []model.Record
				if err := json.Unmarshal(out.Bytes(), &decoded); err != nil {
					t.Fatalf("json output is not valid: %v", err)
				}
				if len(decoded) != 1 || decoded[0].Title != "Example" {
					t.Errorf("json output = %+v", decoded)
				}
			}
		})
	}
}

func TestWriteRecordsToFile(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "out.jsonl")
	if err := writeRecords(io.Discard, path, "jsonl", []model.Record{{URL: "https://example.com"}}); err != nil {
		t.Fatalf("writeRecords() error: %v", err)
	}
	body, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read output: %v", err)
	}
	if !strings.Contains(string(body), "https://example.com") {
		t.Errorf("output = %q, want the record", body)
	}
}

func TestValidateFormat(t *testing.T) {
	t.Parallel()

	if err := validateFormat("jsonl", "jsonl", "json"); err != nil {
		t.Errorf("validateFormat(jsonl) error: %v", err)
	}
	if err := validateFormat("xml", "jsonl", "json"); err == nil {
		t.Error("expected an error for an unsupported format")
	}
	if err := validateFormat("", "jsonl"); err == nil {
		t.Error("expected an error for an empty format")
	}
}

func TestReadJSONLToleratesGarbage(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "records.jsonl")
	content := `{"url":"https://example.com/a"}` + "\n" + `not json` + "\n\n" + `{"url":"https://example.com/b"}` + "\n"
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write fixture: %v", err)
	}

	records, err := readJSONL(path)
	if err != nil {
		t.Fatalf("readJSONL() error: %v", err)
	}
	if len(records) != 2 {
		t.Fatalf("got %d records, want 2", len(records))
	}
}

func TestCrawlCommandEndToEnd(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = fmt.Fprint(w, `<!doctype html><html><head><title>CLI Test</title></head><body><a href="/next">next</a></body></html>`)
	}))
	defer server.Close()

	dataDir := t.TempDir()
	configPath := filepath.Join(t.TempDir(), "config.yaml")
	configBody := fmt.Sprintf(`crawl:
  allow_private_ips: true
  obey_robots: false
  rate_limit_rps: 1000
  burst: 100
storage:
  type: jsonl
  path: %s
logging:
  level: error
  format: text
`, dataDir)
	if err := os.WriteFile(configPath, []byte(configBody), 0o644); err != nil {
		t.Fatalf("write config: %v", err)
	}

	var out bytes.Buffer
	root := newRootCmd()
	root.SetOut(&out)
	root.SetErr(io.Discard)
	root.SetArgs([]string{
		"crawl", server.URL,
		"--config", configPath,
		"--depth", "0",
		"--max-pages", "1",
		"--format", "json",
	})

	if err := root.Execute(); err != nil {
		t.Fatalf("crawl command error: %v", err)
	}

	var records []model.Record
	if err := json.Unmarshal(out.Bytes(), &records); err != nil {
		t.Fatalf("decode output: %v\n%s", err, out.String())
	}
	if len(records) != 1 {
		t.Fatalf("got %d records, want 1", len(records))
	}
	if records[0].Title != "CLI Test" {
		t.Errorf("Title = %q, want %q", records[0].Title, "CLI Test")
	}

	stored, err := os.ReadFile(filepath.Join(dataDir, "crawl.jsonl"))
	if err != nil {
		t.Fatalf("read store: %v", err)
	}
	if !strings.Contains(string(stored), "https://") && !strings.Contains(string(stored), server.URL) {
		t.Errorf("store = %q, want the crawled record", stored)
	}
}
