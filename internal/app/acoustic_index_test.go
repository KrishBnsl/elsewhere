package app

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func TestIndexSurvivesNavigation(t *testing.T) {
	t.Setenv("ELSEWHERE_PREVIEWS", "on")
	t.Setenv("ELSEWHERE_PREVIEW_SECONDS", "30")
	c := newCatalog(t.TempDir())
	d := &discovery{playing: true, song: remoteSong{ID: "00000000000"}, bufferedID: "00000000001"}
	p := player{online: c, engine: &engine{}, live: &liveRadio{ctx: t.Context(), discovery: d}}
	a := &c.indexer
	now := time.Now()
	var rows []remoteSong
	for i := 0; i < 15; i++ {
		rows = append(rows, remoteSong{ID: fmt.Sprintf("%011d", i), Duration: 165, measured: i == 2})
	}
	a.offer(append(rows, rows...))
	a.offer([]remoteSong{{ID: "invalid", Duration: 50}, {ID: "11111111111", Duration: 12}})
	p.tickIndexer(now)
	if a.interval != 30*time.Second || len(a.batch(now, d.bufferedID)) != 12 || a.pending != nil {
		t.Fatal("current, buffered, measured, invalid or duplicate candidate slipped in")
	}
	// Deliver eight successful jobs, including changes while browsing.
	for i := 0; i < 8; i++ {
		id := a.batch(now, d.bufferedID)[0].ID
		result := make(chan indexResult, 1)
		a.pending = result
		a.next = now.Add(a.interval)
		if i == 2 {
			c.stop()
			c.page = catalogPage{mode: "artists"}
		}
		result <- indexResult{id: id}
		p.tickIndexer(now)
		if !a.known[id] || a.added != i+1 || a.pending != nil {
			t.Fatal("lost preview", i)
		}
		now = now.Add(a.interval)
	}
	if len(a.batch(now, d.bufferedID)) != 4 {
		t.Fatal("queue did not advance")
	}
	ctx, cancel := context.WithCancel(t.Context())
	a.cancel = cancel
	a.pending = make(chan indexResult, 1)
	p.live.paused = true
	p.tickIndexer(now)
	if ctx.Err() == nil {
		t.Fatal("pause did not cancel work")
	}
}

func TestIndexRetriesAndOff(t *testing.T) {
	t.Setenv("ELSEWHERE_PREVIEWS", "off")
	c := newCatalog(t.TempDir())
	s := remoteSong{ID: "LrM_Y39Gmhk", Duration: 125}
	c.indexer.offer([]remoteSong{s})
	if len(c.indexer.queue) != 0 {
		t.Fatal("background work queued while disabled")
	}
	t.Setenv("ELSEWHERE_PREVIEWS", "on")
	c = newCatalog(t.TempDir())
	a := &c.indexer
	a.offer([]remoteSong{s})
	now := time.Now()
	result := make(chan indexResult, 1)
	a.pending = result
	result <- indexResult{id: s.ID, err: context.DeadlineExceeded}
	p := player{online: c}
	p.tickIndexer(now)
	if len(a.batch(now, "")) != 0 || len(a.batch(now.Add(time.Hour), "")) != 1 || a.added != 0 {
		t.Fatal("failed preview retry window")
	}
	p.tickIndexer(now.Add(time.Hour))
	if a.pending != nil {
		t.Fatal("launched work without playback")
	}
}
