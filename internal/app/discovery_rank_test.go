package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBlendSources(t *testing.T) {
	in := []remoteSong{{ID: "a", Note: "A", Source: "favorite"}, {ID: "b", Note: "B", Source: "favorite"}, {ID: "c", Note: "A", Source: "favorite"}, {ID: "d", Source: "musicbrainz"}, {ID: "d", Source: "lastfm"}}
	out := blend(in, map[string]candidateScore{"d": {Score: 0.2}})
	if len(out) != 4 || out[0].ID != "a" || out[1].ID != "d" || out[2].ID != "b" {
		t.Fatal(out)
	}
}

func TestPreviewLive(t *testing.T) {
	if os.Getenv("ELSEWHERE_TEST_YOUTUBE") == "" {
		t.Skip("opt-in network test")
	}
	root := t.TempDir()
	t.Setenv("DHUNN_DB", filepath.Join(root, "preview.db"))
	t.Setenv("DHUNN_USER", "test")
	song := remoteSong{ID: "LrM_Y39Gmhk", Title: "Monkeys Spinning Monkeys", Channel: "Kevin MacLeod", Duration: 125, Source: "listenbrainz"}
	e, err := launchMode(true)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	err = preview(ctx, song, e)
	e.close(0)
	if err != nil {
		t.Fatal(err)
	}
	e, err = launchMode(true)
	if err != nil {
		t.Fatal(err)
	}
	defer e.close(0)
	scores, err := e.rank([]remoteSong{song})
	if err != nil || !scores[song.ID].Cached || e.tracks != 0 {
		t.Fatal(scores, e.tracks, err)
	}
	picks, err := e.upcoming(10)
	if err != nil || len(picks) != 0 {
		t.Fatal("preview influenced listening history", picks, err)
	}
	for _, event := range []string{"play", "like", "complete"} {
		if err := e.streamEvent(song, event, 0, nil); err != nil {
			t.Fatal(err)
		}
	}
	after, err := e.rank([]remoteSong{song})
	if err != nil || after[song.ID].Score <= scores[song.ID].Score {
		t.Fatal("source feedback not applied", after, err)
	}
}

func TestProviderBridgeLive(t *testing.T) {
	if os.Getenv("ELSEWHERE_TEST_YOUTUBE") == "" {
		t.Skip("opt-in network test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	rows, err := runCatalog(ctx, []byte(`{"mode":"enrich","seed":{"id":"ZVgHPSyEIqk","title":"Let Down","artist":"Radiohead"}}`))
	if err != nil || len(rows) == 0 {
		t.Fatalf("provider bridge: %v (%d rows)", err, len(rows))
	}
	sources := map[string]int{}
	for _, s := range rows {
		sources[s.Source]++
	}
	t.Log(sources)
	if len(sources) < 2 {
		t.Fatal("expected multiple independent sources")
	}
}
