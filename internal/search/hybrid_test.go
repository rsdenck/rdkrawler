package search

import "testing"

func TestHybridRankBoostsLocalAndDedupes(t *testing.T) {
	local := []Result{
		{Provider: "local", Title: "Local A", URL: "https://example.com/a", Rank: 1},
	}
	web := []Result{
		{Provider: "duckduckgo", Title: "Web duplicate", URL: "https://example.com/a?utm_source=feed", Rank: 1},
		{Provider: "duckduckgo", Title: "Web B", URL: "https://example.com/b", Rank: 2},
	}

	got := HybridRank(local, web)
	if len(got) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(got), got)
	}
	if got[0].Provider != "local" || got[0].URL != "https://example.com/a" {
		t.Errorf("first result should be the boosted local hit: %+v", got[0])
	}
	if got[0].Rank != 1 || got[1].Rank != 2 {
		t.Errorf("ranks not renumbered: %d, %d", got[0].Rank, got[1].Rank)
	}
	if got[1].Title != "Web B" || got[1].Provider != "duckduckgo" {
		t.Errorf("second result should be web B: %+v", got[1])
	}
}

func TestHybridRankEmptyLocal(t *testing.T) {
	web := []Result{
		{Provider: "duckduckgo", Title: "A", URL: "https://example.com/a", Rank: 1},
		{Provider: "duckduckgo", Title: "A dup", URL: "https://example.com/a", Rank: 2},
	}
	got := HybridRank(nil, web)
	if len(got) != 1 {
		t.Fatalf("got %d results, want 1", len(got))
	}
	if got[0].Provider != "duckduckgo" {
		t.Errorf("provider = %q", got[0].Provider)
	}
}

func TestHybridRankEmptyWeb(t *testing.T) {
	local := []Result{{Provider: "x", Title: "L", URL: "https://example.com/l"}}
	got := HybridRank(local, nil)
	if len(got) != 1 || got[0].Provider != "local" {
		t.Fatalf("got %+v", got)
	}
}
