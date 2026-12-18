package app

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestCatalogWelcome(t *testing.T) {
	c := newCatalog(t.TempDir())
	p := player{online: c}
	p.tickCatalog()
	if c.step != 0 || !c.initialized {
		t.Fatal("expected first run")
	}
	for i, v := range []string{"Tame Impala, Radiohead", "jazz", "Let Down", "focus"} {
		if c.step != i {
			t.Fatalf("wrong question %d", c.step)
		}
		p.handle(v)
		if i < 3 {
			p.handle("\r")
		}
	}
	if !reflect.DeepEqual(c.draft, preferences{"Tame Impala, Radiohead", "jazz", "Let Down", ""}) {
		t.Fatal(c.draft)
	}
	p.handle("\x1b")
	if c.input != "Let Down" {
		t.Fatal("back lost song")
	}
	for _, size := range [][2]int{{45, 13}, {90, 25}} {
		rows := p.frame(size[0], size[1])
		if len(rows) != size[1] {
			t.Fatal("bad height")
		}
		for _, row := range rows {
			if textWidth(plainText(row)) != size[0] {
				t.Fatalf("bad width %q", row)
			}
		}
	}
	c.prefs = preferences{"Tame Impala, Radiohead", "jazz", "Let Down", "focus"}
	if !reflect.DeepEqual(c.queries(), []string{"Tame Impala", "Let Down", "jazz", "focus", "Radiohead"}) {
		t.Fatal(c.queries())
	}
	c.step = -1
	c.page = catalogPage{mode: "artists", title: "jazz", items: []remoteSong{{Title: "Test", Kind: "artist", ID: "test"}}}
	c.filter = 1
	p.handle("/")
	p.handle("\t")
	p.handle("\t")
	if c.filter != 2 {
		t.Fatal("tab did not select albums")
	}
	p.handle("\x1b")
	if c.filter != 1 || !strings.Contains(plainText(p.frame(90, 25)[2]), "[artists]") {
		t.Fatal("did not restore category")
	}
}

func TestCatalogLive(t *testing.T) {
	if os.Getenv("ELSEWHERE_TEST_YOUTUBE") == "" {
		t.Skip("opt-in network test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Second)
	defer cancel()
	root := t.TempDir()
	t.Setenv("DHUNN_DB", filepath.Join(root, "empty.db"))
	t.Setenv("DHUNN_USER", "test")
	e, err := launchMode(true)
	if err != nil {
		t.Fatal(err)
	}
	defer e.close(0)
	if e.tracks != 0 || !e.streamLearning {
		t.Fatal("fresh engine not ready")
	}
	c := newCatalog(root)
	defer c.stop()
	p := player{online: c, engine: e}
	p.tickCatalog()
	for _, s := range []string{"Radiohead", "indie rock", "Let Down", "focus"} {
		p.handle(s)
		p.handle("\r")
	}
	for c.pending != nil && ctx.Err() == nil {
		p.tickCatalog()
		time.Sleep(25 * time.Millisecond)
	}
	if len(c.page.items) == 0 {
		t.Fatal("empty home", c.message)
	}
	var saved preferences
	b, err := os.ReadFile(c.path)
	if err != nil || json.Unmarshal(b, &saved) != nil || saved != c.prefs {
		t.Fatal("missing preferences")
	}
	for _, mode := range []string{"artists", "albums", "playlists", "songs"} {
		rows, err := fetchCatalog(ctx, mode, "Radiohead", nil)
		if err != nil || len(rows) == 0 {
			t.Fatalf("%s: %v", mode, err)
		}
		if mode != "songs" {
			details, err := fetchCatalog(ctx, rows[0].Kind, rows[0].ID, nil)
			if err != nil || len(details) == 0 || details[0].Kind != "song" {
				t.Fatalf("opening %s: %v", mode, err)
			}
		}
	}
}

func TestHomeArtistsBeforeHistory(t *testing.T) {
	c := catalog{prefs: preferences{"A, B, C, D, E, F, G, H, I", "Jazz, Pop", "Song", "Focus"}}
	h := enginePick{Artist: "History", Title: "Track", Why: []string{"Based on your listening"}}
	seeds := c.homeSeeds([]enginePick{h, h})
	if len(seeds) != 13 {
		t.Fatal(seeds)
	}
	for i, s := range strings.Split("ABCDEFGHI", "") {
		if seeds[i].Artist != s {
			t.Fatal(seeds)
		}
	}
	if seeds[9].Title != "Song" || seeds[10].Title != "Jazz" || seeds[11].Title != "Focus" || seeds[12].Artist != "History" {
		t.Fatal(seeds)
	}
	c.rotation++
	if c.homeSeeds(nil)[10].Title != "Pop" {
		t.Fatal("genre did not rotate")
	}
}
