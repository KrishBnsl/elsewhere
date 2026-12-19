package app

import (
	"context"
	"testing"
	"time"
)

func TestForYouIsAStartingPoint(t *testing.T) {
	songs := []remoteSong{{ID: "aaaaaaaaaa1", Kind: "song"}, {ID: "bbbbbbbbbb2", Kind: "song"}, {ID: "ccccccccccc", Kind: "song"}}
	for _, mode := range []string{"home", "songs"} {
		lineup := lineupFor(catalogPage{mode: mode, title: "For you", items: songs, index: 1})
		if len(lineup) != 1 || lineup[0].ID != "bbbbbbbbbb2" || lineup[0].reason != "For you" {
			t.Fatalf("%s: only the chosen song, then Melisma: %+v", mode, lineup)
		}
	}
	for _, mode := range []string{"album", "playlist"} {
		if lineup := lineupFor(catalogPage{mode: mode, items: songs, index: 1}); len(lineup) != 2 {
			t.Fatalf("%s keeps its order from the chosen song: %+v", mode, lineup)
		}
	}
}

func TestRerankingForYouLeavesWhatPlaysAlone(t *testing.T) {
	p, d, _ := playingWithNext(t)
	p.online.page = catalogPage{mode: "home", items: []remoteSong{{ID: "aaaaaaaaaa1"}, {ID: "bbbbbbbbbb2"}}}
	p.applyRanking([]remoteSong{{ID: "bbbbbbbbbb2"}, {ID: "aaaaaaaaaa1"}})
	if len(d.lineup) != 0 {
		t.Fatalf("For You's order shouldn't become the play order: %+v", d.lineup)
	}
}

func TestALikeOnlineKeepsTheSearchGoing(t *testing.T) {
	lookup, cancelLookup := context.WithCancel(t.Context())
	p, d, _ := playingWithNext(t)
	d.cancelLookup = cancelLookup
	next := &remoteSong{ID: "bbbbbbbbbb2"}
	d.upNext = next
	p.popup = true
	p.toggleLike()
	if lookup.Err() != nil || d.pending == nil || d.upNext != next {
		t.Fatal("a like online shouldn't restart the search for the next song")
	}
	if d.favourite != "" || p.notice != "Liked" {
		t.Fatalf("favourite %q, notice %q", d.favourite, p.notice)
	}
}

func TestNoticesFadeOnTheOnlineScreen(t *testing.T) {
	p, _, _ := playingWithNext(t)
	t0 := time.Unix(1_000_000, 0)
	p.notice = "Liked"
	p.fadeNotice(t0)
	p.fadeNotice(t0.Add(4 * time.Second))
	if p.notice != "Liked" {
		t.Fatal("a notice should stay a few seconds")
	}
	p.fadeNotice(t0.Add(6 * time.Second))
	if p.notice != "" {
		t.Fatal("then fade")
	}
	p.notice = "Liked" // the same text again is a new notice
	p.fadeNotice(t0.Add(7 * time.Second))
	p.fadeNotice(t0.Add(10 * time.Second))
	if p.notice != "Liked" {
		t.Fatal("a repeated notice starts its own few seconds")
	}
}

func TestPreviewsWaitWhileTheNextSongIsChosen(t *testing.T) {
	t.Setenv("ELSEWHERE_PREVIEWS", "on")
	t.Setenv("ELSEWHERE_PREVIEW_SECONDS", "30")
	p, d, _ := playingWithNext(t)
	p.engine = &engine{dead: true} // previews that start fail at once
	p.live.ctx = t.Context()
	d.pending = nil
	d.optionsCh = make(chan []remoteSong) // the next song's radio list is being measured
	a := &p.online.indexer
	a.offer([]remoteSong{{ID: "ccccccccccc", Duration: 200}})
	ctx, cancel := context.WithCancel(t.Context())
	a.cancel, a.pending = cancel, make(chan indexResult, 1)
	now := time.Now().Add(time.Hour)
	p.tickIndexer(now)
	if ctx.Err() == nil {
		t.Fatal("a running preview should stop while the next song is measured")
	}
	a.pending = nil
	p.tickIndexer(now)
	if a.pending != nil {
		t.Fatal("no new preview while the next song is measured")
	}
	d.optionsCh = nil                   // measuring done
	p.tickIndexer(now.Add(time.Minute)) // playback counts as active again, after a short wait
	p.tickIndexer(now.Add(2 * time.Minute))
	if a.pending == nil {
		t.Fatal("previews resume once the next song is chosen")
	}
	a.interrupt()
}

func TestOnlyThePickedSongIsYourChoice(t *testing.T) {
	songs := []remoteSong{{ID: "aaaaaaaaaa1", Kind: "song"}, {ID: "bbbbbbbbbb2", Kind: "song"}, {ID: "ccccccccccc", Kind: "song"}}
	lineup := lineupFor(catalogPage{mode: "album", items: songs, index: 0})
	if !lineup[0].chosen || lineup[1].chosen || lineup[2].chosen {
		t.Fatalf("only the song you picked is where Melisma carries on from: %+v", lineup)
	}
	// Songs that follow in an album play without being taken as your choice.
	d := &discovery{lineup: lineup[1:], seen: map[string]bool{}}
	p := &player{online: newCatalog(t.TempDir()), live: &liveRadio{ctx: t.Context(), discovery: d}}
	p.live.paused = true // stop before starting playback
	p.tickDiscovery(d)
	d.peekNext()
	if d.upNext == nil || d.upNext.chosen {
		t.Fatalf("the album's next song isn't your choice: %+v", d.upNext)
	}
}
