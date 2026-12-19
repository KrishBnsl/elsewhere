package app

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func requests(t *testing.T, logPath string) string {
	t.Helper()
	data, _ := os.ReadFile(logPath)
	return string(data)
}

func onlineEngine(t *testing.T) (*engine, string) {
	t.Helper()
	logPath := fakeEngine(t)
	t.Setenv("FAKE_ENGINE_PROTOCOL", "2")
	e, err := launchMode(true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { e.close(0) })
	return e, logPath
}

func TestOnlineModeNeedsProtocol2(t *testing.T) {
	fakeEngine(t)
	if _, err := launchMode(true); err == nil || !strings.Contains(err.Error(), "update dhunn") {
		t.Fatalf("an old engine should be refused online, got %v", err)
	}
	e, _ := onlineEngine(t)
	if !e.streamLearning {
		t.Fatal("protocol 2 means Elsewhere can measure songs")
	}
}

func TestMeasureRankAndPickUseRefs(t *testing.T) {
	e, logPath := onlineEngine(t)
	song := remoteSong{ID: "aaaaaaaaaa1", Title: "Weird Fishes", Channel: "Radiohead", Duration: 318}
	if err := e.measure(song, json.RawMessage(`{"version":1}`), []byte("RIFF")); err != nil {
		t.Fatal(err)
	}
	ranks, err := e.rankRefs([]string{"yt:aaaaaaaaaa1", "yt:bbbbbbbbbb2"})
	if err != nil || !ranks["yt:aaaaaaaaaa1"].Measured || ranks["yt:bbbbbbbbbb2"].Measured {
		t.Fatalf("ranks %+v %v", ranks, err)
	}
	pick, err := e.pickFrom([]string{"yt:aaaaaaaaaa1", "yt:bbbbbbbbbb2"})
	if err != nil || pick.Path != "yt:bbbbbbbbbb2" || len(pick.Why) == 0 {
		t.Fatalf("pick %+v %v", pick, err)
	}
	log := requests(t, logPath)
	for _, want := range []string{"measure yt:aaaaaaaaaa1", "rank", "next"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in\n%s", want, log)
		}
	}
	if strings.Contains(log, "stream") {
		t.Errorf("protocol 2 has no stream requests:\n%s", log)
	}
}

func onlinePlayer(t *testing.T) (*player, *discovery, string) {
	saved := prefetchLink
	prefetchLink = func(string) {}
	t.Cleanup(func() { prefetchLink = saved })
	e, logPath := onlineEngine(t)
	d := &discovery{playing: true, song: remoteSong{ID: "aaaaaaaaaa1", Title: "A", Duration: 200}, events: make(chan string)}
	p := &player{engine: e, online: newCatalog(t.TempDir()), live: &liveRadio{discovery: d},
		active: discoveryAlbum(remoteSong{ID: "aaaaaaaaaa1"}), popup: true}
	p.online.initialized = true
	return p, d, logPath
}

func TestStreamFeedbackUsesRefs(t *testing.T) {
	p, _, logPath := onlinePlayer(t)
	p.recordDiscovery("like")
	p.recordDiscovery("skip")
	p.recordDiscovery("complete")
	log := requests(t, logPath)
	for _, want := range []string{"like yt:aaaaaaaaaa1", "skip", "finished"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in\n%s", want, log)
		}
	}
}

func TestSteeringFromTheOnlineScreen(t *testing.T) {
	p, d, logPath := onlinePlayer(t)
	for _, key := range []string{"f", "b", "S"} {
		p.catalogKey(key)
	}
	for _, key := range []string{":", "u", "s", "u", "a", "l", "\r"} {
		p.catalogKey(key)
	}
	p.catalogKey("d")
	log := requests(t, logPath)
	for _, want := range []string{"further", "back", "surprise", "mode", "dislike yt:aaaaaaaaaa1"} {
		if !strings.Contains(log, want) {
			t.Errorf("missing %q in\n%s", want, log)
		}
	}
	if d.playing {
		t.Error("never again should move on to the next song")
	}
}

func TestSteeringUpdatesNextAtOnce(t *testing.T) {
	p, d, logPath := onlinePlayer(t)
	d.options = radioList("bbbbbbbbbb1", "ccccccccccc")
	p.catalogKey("f")
	log := requests(t, logPath)
	i, j := strings.Index(log, "further"), strings.LastIndex(log, "rank")
	if i < 0 || j < i {
		t.Fatalf("after steering, Next should be re-ranked:\n%s", log)
	}
	if d.upNext == nil || d.upNext.ID != "bbbbbbbbbb1" {
		t.Fatalf("Next should be the top-ranked measured song, got %+v", d.upNext)
	}
}

func TestOnlineAsksCLAPToCountForMore(t *testing.T) {
	t.Setenv("FAKE_ENGINE_CLAP", "1")
	e, logPath := onlineEngine(t)
	if !e.clap {
		t.Fatal("the engine said it has CLAP")
	}
	if log := requests(t, logPath); !strings.Contains(log, "hello <nil> <nil> clap_share=0.5") {
		t.Fatalf("online, hello should ask for half CLAP:\n%s", log)
	}
}

func TestMeasureSendsAudioOnlyWhenCLAPCanUseIt(t *testing.T) {
	song := remoteSong{ID: "aaaaaaaaaa1", Title: "A", Duration: 200}
	e, logPath := onlineEngine(t) // without the model
	e.measure(song, json.RawMessage(`{}`), []byte("RIFF…"))
	if log := requests(t, logPath); strings.Contains(log, "audio") {
		t.Fatalf("no model, no audio:\n%s", log)
	}
	t.Setenv("FAKE_ENGINE_CLAP", "1")
	e, logPath = onlineEngine(t)
	e.measure(song, json.RawMessage(`{}`), []byte("RIFF…"))
	if log := requests(t, logPath); !strings.Contains(log, "measure yt:aaaaaaaaaa1 <nil> audio") {
		t.Fatalf("with the model, measure carries the audio:\n%s", log)
	}
}
