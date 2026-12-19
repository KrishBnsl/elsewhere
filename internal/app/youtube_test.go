package app

import (
	"context"
	"elsewhere/internal/melisma"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDiscoveryOff(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	p := player{live: &liveRadio{discovery: &discovery{}, cancel: cancel}}
	p.startDiscovery("off")
	if ctx.Err() == nil || p.live != nil {
		t.Fatal("session still running")
	}
}

func TestDiscoveryLive(t *testing.T) {
	if os.Getenv("ELSEWHERE_TEST_YOUTUBE") == "" {
		t.Skip("opt-in network test")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	song := chooseFrom(radioOptions(ctx, enginePick{Artist: "Kevin MacLeod", Title: "Monkeys Spinning Monkeys"}, "", map[string]bool{}, nil, nil), nil)
	if song.ID == "" {
		t.Fatal("no related song")
	}
	t.Log(song)
	events := make(chan string, 2)
	sample := &streamSample{ready: make(chan struct{})}
	done := make(chan struct{})
	m := newMPV(ctx, 0)
	go streamSong(ctx, m, song.ID, events, sample, done)
	if <-events != "playing" {
		t.Fatal("playback failed")
	}
	d := discovery{mpv: m}
	d.control("pause", true)
	summary, wav, err := sample.analyze(done)
	if err != nil {
		t.Fatal(err)
	}
	cancel()
	select {
	case <-events:
	case <-time.After(5 * time.Second):
		t.Fatal("stream did not exit")
	}
	verifyStreamLearning(t, song, summary, wav)
}

func verifyStreamLearning(t *testing.T, song remoteSong, summary, wav []byte) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("DHUNN_DB", filepath.Join(root, "test.db"))
	t.Setenv("DHUNN_USER", "test")
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	path, err := melisma.Command()
	if err != nil {
		t.Fatal(err)
	}
	for _, freq := range []string{"220", "440", "880"} {
		if err := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency="+freq+":duration=8", filepath.Join(root, freq+".wav")).Run(); err != nil {
			t.Fatal(err)
		}
	}
	for _, args := range [][]string{{"user", "add", "test"}, {"analyze", root}} {
		if out, err := exec.Command(path, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", out, err)
		}
	}
	e, err := launchEngine()
	if err != nil {
		t.Fatal(err)
	}
	func() {
		defer e.close(0)
		if !e.streamLearning {
			t.Fatal("stream learning unavailable")
		}
		if err := e.measure(song, summary, wav); err != nil {
			t.Fatal(err)
		}
		e.tell("played", "path", ref(song.ID))
		e.tell("like", "path", ref(song.ID))
		e.tell("finished")
	}()
	e, err = launchEngine()
	if err != nil {
		t.Fatal(err)
	}
	defer e.close(0)
	if paths, err := e.library(); err != nil || len(paths) != 4 || !paths[ref(song.ID)] || e.tracks != 4 {
		t.Fatalf("wrong library: %v %v %d", paths, err, e.tracks)
	}
	reply, err := e.request(map[string]any{"op": "profile"})
	if err != nil || !strings.Contains(strings.Join(reply.Lines, " "), song.Title) {
		t.Fatalf("missing stream in profile: %v %v", reply.Lines, err)
	}
}

func TestDiscoverySelection(t *testing.T) {
	songs := []remoteSong{{ID: "seed", Duration: 200}, {ID: "repeat", Duration: 180}, {ID: "short", Duration: 10}, {ID: "mix", Duration: 3600}, {ID: "same", Title: "SEED", Duration: 200}, {ID: "new", Title: "Other", Duration: 180, reason: "reason"}}
	seen := map[string]bool{"repeat": true}
	got := chooseFrom(gatherOptions(songs, "seed", "Seed", seen, nil, nil, nil, nil), nil)
	if got.ID != "new" || got.reason != "reason" {
		t.Fatal(got)
	}
	seen["new"] = true
	if chooseFrom(gatherOptions(songs, "seed", "Seed", seen, nil, nil, nil, nil), nil).ID != "" {
		t.Fatal("repeated song")
	}
}

func TestDiscoveryFeedback(t *testing.T) {
	lookup, cancelLookup := context.WithCancel(t.Context())
	stream, cancelStream := context.WithCancel(t.Context())
	d := &discovery{cancelLookup: cancelLookup, cancel: cancelStream, playing: true, pending: make(chan remoteSong), events: make(chan string)}
	p := player{live: &liveRadio{discovery: d}, active: discoveryAlbum(remoteSong{ID: "LrM_Y39Gmhk"}), popup: true}
	p.toggleLike()
	if d.favourite != "LrM_Y39Gmhk" || d.pending != nil || lookup.Err() == nil || stream.Err() != nil {
		t.Fatal("like should replace only the pending lookup")
	}
	p.handlePlayback(">")
	if stream.Err() == nil || d.playing || d.events != nil {
		t.Fatal("skip didn't stop stream")
	}
}
