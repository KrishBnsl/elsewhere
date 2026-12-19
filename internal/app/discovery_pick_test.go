package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
)

// fakeChooser stands in for Melisma: some songs are measured, and it picks `pick`.
type fakeChooser struct {
	measured map[string]bool
	pick     string
	why      []string
	pickErr  error
	offered  []string
	sent     []string
}

func (f *fakeChooser) rankRefs(refs []string) (map[string]engineRank, error) {
	out := map[string]engineRank{}
	for _, r := range refs {
		out[r] = engineRank{Path: r, Measured: f.measured[r]}
	}
	return out, nil
}

func (f *fakeChooser) measure(s remoteSong, summary json.RawMessage) error {
	f.sent = append(f.sent, s.ID)
	f.measured[ref(s.ID)] = true
	return nil
}

func (f *fakeChooser) pickFrom(refs []string) (enginePick, error) {
	f.offered = refs
	if f.pickErr != nil {
		return enginePick{}, f.pickErr
	}
	return enginePick{OK: true, Path: f.pick, Why: f.why}, nil
}

func sampleOK(remoteSong) (json.RawMessage, error) { return json.RawMessage(`{}`), nil }
func always() bool                                 { return true }

func radioList(ids ...string) []remoteSong {
	var out []remoteSong
	for _, id := range ids {
		out = append(out, remoteSong{ID: id, Title: "Song " + id, Channel: "Artist", Duration: 200})
	}
	return out
}

func TestMelismaPicksFromTheRadioList(t *testing.T) {
	songs := append(radioList("seed00000000", "aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc"),
		remoteSong{ID: "short000000", Title: "Short", Duration: 20})
	f := &fakeChooser{measured: map[string]bool{"yt:aaaaaaaaaaa": true, "yt:bbbbbbbbbbb": true},
		pick: "yt:bbbbbbbbbbb", why: []string{"close to Weird Fishes"}}
	got := pickNext(songs, "seed00000000", "Seed", map[string]bool{}, f, sampleOK, always)
	if got.ID != "bbbbbbbbbbb" || !strings.Contains(got.reason, "close to Weird Fishes") {
		t.Fatalf("got %+v", got)
	}
	if !slices.Equal(f.sent, []string{"ccccccccccc"}) {
		t.Errorf("should measure only the unmeasured song, measured %v", f.sent)
	}
	if !slices.Equal(f.offered, []string{"yt:aaaaaaaaaaa", "yt:bbbbbbbbbbb", "yt:ccccccccccc"}) {
		t.Errorf("offered %v (not the seed, not too short)", f.offered)
	}
}

func TestMeasuringStopsAtTheBudget(t *testing.T) {
	var ids []string
	for i := range 20 {
		ids = append(ids, fmt.Sprintf("song%07d", i))
	}
	f := &fakeChooser{measured: map[string]bool{}, pick: "yt:song0000003"}
	pickNext(radioList(ids...), "seed00000000", "Seed", map[string]bool{}, f, sampleOK, always)
	if len(f.sent) != measureBudget || measureBudget != 12 {
		t.Fatalf("measured %d songs, want %d", len(f.sent), measureBudget)
	}
}

func TestNothingIsMeasuredWhileYouTubeWantsASignIn(t *testing.T) {
	f := &fakeChooser{measured: map[string]bool{}, pickErr: errors.New("none of these songs have been measured")}
	got := pickNext(radioList("aaaaaaaaaaa", "bbbbbbbbbbb"), "seed00000000", "Seed", map[string]bool{}, f, sampleOK, func() bool { return false })
	if len(f.sent) != 0 {
		t.Fatalf("measured %v during a pause", f.sent)
	}
	if got.ID != "aaaaaaaaaaa" {
		t.Fatalf("should fall back to YouTube's order, got %q", got.ID)
	}
}

func TestYouTubesOrderWithoutMelisma(t *testing.T) {
	got := pickNext(radioList("aaaaaaaaaaa", "bbbbbbbbbbb"), "seed00000000", "Seed", map[string]bool{"aaaaaaaaaaa": true}, nil, sampleOK, always)
	if got.ID != "bbbbbbbbbbb" || got.Source != "youtube-radio" {
		t.Fatalf("got %+v", got)
	}
}

func TestYouTubesOrderWhenMelismaCantChoose(t *testing.T) {
	for _, f := range []*fakeChooser{
		{measured: map[string]bool{}, pickErr: errors.New("that's the whole library")},
		{measured: map[string]bool{}, pick: "yt:notinthelist"},
	} {
		got := pickNext(radioList("aaaaaaaaaaa", "bbbbbbbbbbb"), "seed00000000", "Seed", map[string]bool{}, f, sampleOK, always)
		if got.ID != "aaaaaaaaaaa" {
			t.Fatalf("got %q", got.ID)
		}
	}
}
