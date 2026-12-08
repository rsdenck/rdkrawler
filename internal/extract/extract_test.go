package extract

import (
	"strings"
	"testing"
)

const fixture = `<!doctype html>
<html lang="pt-BR">
<head>
  <title> Page  Title </title>
  <meta name="description" content="A description">
  <meta property="og:title" content="OG Title">
  <link rel="canonical" href="/canonical">
  <base href="https://example.com/docs/">
  <script>var secret = "nope";</script>
  <style>.x { color: red; }</style>
</head>
<body>
  <h1>Hello</h1><p>World &amp; friends.</p>
  <noscript>Enable JS</noscript>
  <a href="page2">Next</a>
  <a href="/root">Root</a>
  <a href="mailto:x@example.com">Mail</a>
  <a href="page2">Duplicate</a>
</body>
</html>`

func TestHTML(t *testing.T) {
	t.Parallel()

	result, err := HTML("https://example.com/page", []byte(fixture))
	if err != nil {
		t.Fatalf("HTML() error: %v", err)
	}

	if result.Title != "Page Title" {
		t.Errorf("Title = %q, want %q", result.Title, "Page Title")
	}
	if result.Description != "A description" {
		t.Errorf("Description = %q, want %q", result.Description, "A description")
	}
	if result.Lang != "pt-BR" {
		t.Errorf("Lang = %q, want %q", result.Lang, "pt-BR")
	}
	if result.Canonical != "https://example.com/canonical" {
		t.Errorf("Canonical = %q, want %q", result.Canonical, "https://example.com/canonical")
	}
	if result.Metadata["og:title"] != "OG Title" {
		t.Errorf("Metadata[og:title] = %q, want %q", result.Metadata["og:title"], "OG Title")
	}

	if !strings.Contains(result.Text, "Hello") || !strings.Contains(result.Text, "World & friends.") {
		t.Errorf("Text = %q, want visible body text", result.Text)
	}
	for _, unwanted := range []string{"secret", "color: red", "Enable JS", "Page Title"} {
		if strings.Contains(result.Text, unwanted) {
			t.Errorf("Text contains %q, want it excluded: %q", unwanted, result.Text)
		}
	}

	wantLinks := []string{
		"https://example.com/docs/page2",
		"https://example.com/root",
	}
	if len(result.Links) != len(wantLinks) {
		t.Fatalf("Links = %v, want %v", result.Links, wantLinks)
	}
	for i, want := range wantLinks {
		if result.Links[i] != want {
			t.Errorf("Links[%d] = %q, want %q", i, result.Links[i], want)
		}
	}

	if len(result.Fingerprint) != 64 {
		t.Errorf("Fingerprint = %q, want a sha256 hex digest", result.Fingerprint)
	}
}

func TestHTMLEmpty(t *testing.T) {
	t.Parallel()

	if _, err := HTML("https://example.com", nil); err == nil {
		t.Fatal("expected an error for an empty document")
	}
}
