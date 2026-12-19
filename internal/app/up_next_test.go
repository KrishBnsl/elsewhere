package app

import (
	"strings"
	"testing"
)

func playingWithNext(t *testing.T) (*player, *discovery, chan remoteSong) {
	t.Helper()
	pending := make(chan remoteSong, 1)
	d := &discovery{playing: true, events: make(chan string), pending: pending,
		song: remoteSong{ID: "aaaaaaaaaa1", Title: "Hungry People", Channel: "The Happy Fits", Duration: 142}}
	c := newCatalog(t.TempDir())
	c.initialized, c.step = true, -1
	c.page = catalogPage{mode: "home", title: "For you"}
	p := &player{online: c, live: &liveRadio{discovery: d}, active: discoveryAlbum(d.song), volume: 70}
	return p, d, pending
}

func TestTheNextPickShowsBeforeItPlays(t *testing.T) {
	p, d, pending := playingWithNext(t)
	screen := func() string { return plainText(strings.Join(p.frame(120, 30), "\n")) }
	if !strings.Contains(screen(), "finding the next song") {
		t.Fatalf("while Melisma measures, say so:\n%s", screen())
	}
	pending <- remoteSong{ID: "bbbbbbbbbb2", Title: "Do What You Want", Channel: "The Happy Fits",
		reason: "similar rhythm to The Happy Fits – Hungry People", Source: "melisma"}
	d.peekNext()
	if d.upNext == nil || d.upNext.ID != "bbbbbbbbbb2" || d.pending == nil {
		t.Fatalf("the pick should be kept until the song ends, upNext %+v", d.upNext)
	}
	if s := screen(); !strings.Contains(s, "Next") || !strings.Contains(s, "Do What You Want") ||
		!strings.Contains(s, "similar rhythm") {
		t.Fatalf("missing the next pick:\n%s", s)
	}
}

func TestALikeForgetsTheNextPick(t *testing.T) {
	_, d, _ := playingWithNext(t)
	d.upNext = &remoteSong{ID: "bbbbbbbbbb2"}
	d.follow("aaaaaaaaaa1")
	if d.upNext != nil {
		t.Fatal("liking re-aims the search, so the old pick goes")
	}
}

func TestForYouLeavesOutLongCompilations(t *testing.T) {
	rows := []remoteSong{
		{ID: "aaaaaaaaaa1", Kind: "song", Title: "Imagine", Duration: 188},
		{ID: "bbbbbbbbbb2", Kind: "song", Title: "Soft Rock Ballads 70s 80s 90s", Duration: 95*60 + 12},
		{ID: "ccccccccccc", Kind: "song", Title: "Unknown length"},
		{ID: "MPREb_album", Kind: "album", Title: "An album"},
	}
	var titles []string
	for _, s := range playableHome(rows) {
		titles = append(titles, s.Title)
	}
	if strings.Join(titles, "|") != "Imagine|Unknown length|An album" {
		t.Fatalf("got %v", titles)
	}
}

func TestTheWayHomeIsShownWhilePlaying(t *testing.T) {
	p, _, _ := playingWithNext(t)
	p.online.page = catalogPage{mode: "songs", title: "so alright"}
	rows := p.frame(160, 30)
	if hints := plainText(rows[len(rows)-1]); !strings.Contains(hints, "H For You") {
		t.Fatalf("hints %q", hints)
	}
}
