package search

import (
	"testing"
)

func TestDedupePreservesFirstOccurrence(t *testing.T) {
	t.Parallel()

	results := []Result{
		{Title: "first", URL: "https://example.com/a?utm_source=x"},
		{Title: "second", URL: "https://example.com/a"},
		{Title: "third", URL: "https://example.com/b"},
		{Title: "empty", URL: ""},
	}
	deduped := Dedupe(results)
	if len(deduped) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(deduped), deduped)
	}
	if deduped[0].Title != "first" {
		t.Errorf("deduped[0].Title = %q, want first", deduped[0].Title)
	}
	if deduped[1].Title != "third" {
		t.Errorf("deduped[1].Title = %q, want third", deduped[1].Title)
	}
}

func TestRenumber(t *testing.T) {
	t.Parallel()

	results := []Result{{Rank: 5}, {Rank: 9}, {Rank: 1}}
	Renumber(results)
	for i, result := range results {
		if result.Rank != i+1 {
			t.Errorf("results[%d].Rank = %d, want %d", i, result.Rank, i+1)
		}
	}
}
