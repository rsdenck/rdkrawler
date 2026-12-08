package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestExtract(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/health":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		case "/extract":
			var req extractRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.URL == "" || req.HTML == "" {
				http.Error(w, "missing fields", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode(extractResponse{Text: "sidecar text", Metadata: map[string]string{"title": "T"}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := New(server.URL, true, slog.New(slog.DiscardHandler))
	text, err := client.Extract(context.Background(), "https://example.com", "<html><body>x</body></html>")
	if err != nil {
		t.Fatalf("Extract() error: %v", err)
	}
	if text != "sidecar text" {
		t.Errorf("Extract() = %q, want %q", text, "sidecar text")
	}
}

func TestExtractWhenDisabled(t *testing.T) {
	t.Parallel()

	client := New("http://127.0.0.1:1", false, slog.New(slog.DiscardHandler))
	if client.Enabled() {
		t.Fatal("Enabled() = true, want false")
	}
	if _, err := client.Extract(context.Background(), "https://example.com", "<html></html>"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Extract() error = %v, want ErrUnavailable", err)
	}
}

func TestExtractWhenUnreachable(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "boom", http.StatusInternalServerError)
	}))
	defer server.Close()

	client := New(server.URL, true, slog.New(slog.DiscardHandler))
	if _, err := client.Extract(context.Background(), "https://example.com", "<html></html>"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Extract() error = %v, want ErrUnavailable", err)
	}
}
