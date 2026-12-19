package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// fakeChooser stands in for Melisma: some songs are measured, it ranks by `scores`
// and picks `pick`.
type fakeChooser struct {
	mu       sync.Mutex
	measured map[string]bool
	scores   map[string]float64
	pick     string
	why      []string
	pickErr  error
	offered  []string
	sent     []string
}

func (f *fakeChooser) rankRefs(refs []string) (map[string]engineRank, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]engineRank{}
	for _, r := range refs {
		rank := engineRank{Path: r, Measured: f.measured[r]}
		if s, ok := f.scores[r]; ok && rank.Measured {
			rank.Score = &s
			rank.Why = []string{"why " + r}
		}
		out[r] = rank
	}
	return out, nil
}

func (f *fakeChooser) measure(s remoteSong, summary json.RawMessage, wav []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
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

func sampleOK(remoteSong) (json.RawMessage, []byte, error) { return json.RawMessage(`{}`), nil, nil }
func always() bool                                         { return true }

func radioList(ids ...string) []remoteSong {
	var out []remoteSong
	for _, id := range ids {
		out = append(out, remoteSong{ID: id, Title: "Song " + id, Channel: "Artist", Duration: 200})
	}
	return out
}

func manySongs(n int) []remoteSong {
	var ids []string
	for i := range n {
		ids = append(ids, fmt.Sprintf("song%07d", i))
	}
	return radioList(ids...)
}

func TestGatheringMeasuresTheUnmeasuredRadioSongs(t *testing.T) {
	songs := append(radioList("seed00000000", "aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc"),
		remoteSong{ID: "short000000", Title: "Short", Duration: 20})
	f := &fakeChooser{measured: map[string]bool{"yt:aaaaaaaaaaa": true, "yt:bbbbbbbbbbb": true}}
	opts := gatherOptions(songs, "seed00000000", "Seed", map[string]bool{}, f, sampleOK, always, nil)
	var ids []string
	for _, s := range opts {
		ids = append(ids, s.ID)
	}
	if !slices.Equal(ids, []string{"aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc"}) {
		t.Errorf("options %v (not the seed, not too short)", ids)
	}
	if !slices.Equal(f.sent, []string{"ccccccccccc"}) {
		t.Errorf("should measure only the unmeasured song, measured %v", f.sent)
	}
}

func TestMeasuringThreeAtATimeWithinTheBudget(t *testing.T) {
	f := &fakeChooser{measured: map[string]bool{}}
	var running, most atomic.Int32
	slow := func(remoteSong) (json.RawMessage, []byte, error) {
		n := running.Add(1)
		for m := most.Load(); n > m && !most.CompareAndSwap(m, n); m = most.Load() {
		}
		time.Sleep(20 * time.Millisecond)
		running.Add(-1)
		return json.RawMessage(`{}`), nil, nil
	}
	var batches []int
	gatherOptions(manySongs(20), "seed00000000", "Seed", map[string]bool{}, f, slow, always, func(opts []remoteSong) {
		batches = append(batches, len(f.sent))
	})
	if len(f.sent) != measureBudget || measureBudget != 12 {
		t.Fatalf("measured %d songs, want %d", len(f.sent), measureBudget)
	}
	if most.Load() != 3 {
		t.Fatalf("measured %d at once, want 3", most.Load())
	}
	if !slices.Equal(batches, []int{0, 3, 6, 9, 12}) {
		t.Fatalf("the list should arrive before measuring (for an early skip), then after each batch of 3: %v", batches)
	}
}

func TestNothingIsMeasuredWhileYouTubeWantsASignIn(t *testing.T) {
	f := &fakeChooser{measured: map[string]bool{}}
	gatherOptions(radioList("aaaaaaaaaaa", "bbbbbbbbbbb"), "seed00000000", "Seed", map[string]bool{}, f, sampleOK, func() bool { return false }, nil)
	if len(f.sent) != 0 {
		t.Fatalf("measured %v during a pause", f.sent)
	}
}

func TestNextIsTheTopRankedMeasuredSong(t *testing.T) {
	f := &fakeChooser{measured: map[string]bool{"yt:aaaaaaaaaaa": true, "yt:bbbbbbbbbbb": true},
		scores: map[string]float64{"yt:aaaaaaaaaaa": 0.2, "yt:bbbbbbbbbbb": 0.7}}
	top := topRanked(radioList("aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc"), f)
	if top == nil || top.ID != "bbbbbbbbbbb" || top.reason != "why yt:bbbbbbbbbbb" {
		t.Fatalf("got %+v", top)
	}
	if topRanked(radioList("ccccccccccc"), f) != nil {
		t.Fatal("nothing measured, nothing to show yet")
	}
}

func TestMelismaPicksWhenTheSongEnds(t *testing.T) {
	f := &fakeChooser{measured: map[string]bool{}, pick: "yt:bbbbbbbbbbb", why: []string{"close to Weird Fishes"}}
	got := chooseFrom(radioList("aaaaaaaaaaa", "bbbbbbbbbbb"), f)
	if got.ID != "bbbbbbbbbbb" || got.Source != "melisma" || !strings.Contains(got.reason, "close to Weird Fishes") {
		t.Fatalf("got %+v", got)
	}
	if !slices.Equal(f.offered, []string{"yt:aaaaaaaaaaa", "yt:bbbbbbbbbbb"}) {
		t.Errorf("offered %v", f.offered)
	}
}

func TestYouTubesOrderWhenMelismaCantChoose(t *testing.T) {
	for _, f := range []chooser{
		nil,
		&fakeChooser{measured: map[string]bool{}, pickErr: errors.New("that's the whole library")},
		&fakeChooser{measured: map[string]bool{}, pick: "yt:notinthelist"},
	} {
		got := chooseFrom(radioList("aaaaaaaaaaa", "bbbbbbbbbbb"), f)
		if got.ID != "aaaaaaaaaaa" || got.Source != "youtube-radio" {
			t.Fatalf("got %+v", got)
		}
	}
}

func TestTheSongShownAsNextIsTheOneThatPlays(t *testing.T) {
	d := &discovery{options: radioList("aaaaaaaaaaa", "bbbbbbbbbbb", "ccccccccccc")}
	if got := d.nextChoices(); len(got) != 3 {
		t.Fatalf("nothing shown yet: Melisma picks from all options, got %v", got)
	}
	d.upNext = &remoteSong{ID: "bbbbbbbbbbb"}
	if got := d.nextChoices(); len(got) != 1 || got[0].ID != "bbbbbbbbbbb" {
		t.Fatalf("what you saw as Next is what plays, got %v", got)
	}
}
