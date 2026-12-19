package youtube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func TestBotChecksAreRecognised(t *testing.T) {
	for _, msg := range []string{
		"ERROR: [youtube] K8v_DaCcORQ: Please sign in. This helps protect our community. Use --cookies-from-browser",
		"ERROR: [youtube] abc: Sign in to confirm you're not a bot. Use --cookies-from-browser",
		"Sign in to confirm you’re not a bot",
	} {
		if !IsBotCheck(errors.New(msg)) {
			t.Errorf("not recognised: %q", msg)
		}
	}
	for _, msg := range []string{"ERROR: [youtube] abc: Video unavailable", "media server: 403 Forbidden"} {
		if IsBotCheck(errors.New(msg)) {
			t.Errorf("not a bot check: %q", msg)
		}
	}
	if IsBotCheck(nil) {
		t.Error("nil is not a bot check")
	}
}

func TestMeasuringPausesAfterABotCheck(t *testing.T) {
	var h health
	t0 := time.Unix(1_000_000, 0)
	if !h.measureAllowed(t0) {
		t.Fatal("measuring should start allowed")
	}
	h.note(errors.New("Please sign in. This helps protect our community."), t0)
	if h.measureAllowed(t0.Add(14 * time.Minute)) {
		t.Error("measuring should pause for 15 minutes after a bot check")
	}
	if !h.measureAllowed(t0.Add(15*time.Minute + time.Second)) {
		t.Error("measuring should resume after 15 minutes")
	}
}

func TestRepeatedFailuresMeanYouTubeChanged(t *testing.T) {
	var h health
	now := time.Unix(1_000_000, 0)
	broken := errors.New("ERROR: [youtube] abc: Unable to extract player response")
	h.note(broken, now)
	h.note(broken, now)
	if h.stale() {
		t.Fatal("two failures are not enough")
	}
	h.note(nil, now)
	h.note(broken, now)
	h.note(broken, now)
	if h.stale() {
		t.Fatal("a success in between resets the count")
	}
	h.note(context.Canceled, now)
	h.note(errors.New("Sign in to confirm you're not a bot"), now)
	if h.stale() {
		t.Fatal("cancelled requests and bot checks don't count")
	}
	h.note(broken, now)
	if !h.stale() {
		t.Fatal("three failures in a row should say YouTube changed")
	}
	h.note(nil, now)
	if h.stale() {
		t.Fatal("a success clears it")
	}
}

func TestSamplingWaitsOutABotCheck(t *testing.T) {
	saved := state
	t.Cleanup(func() { state = saved })
	state = health{}
	state.note(errors.New("Sign in to confirm you're not a bot"), time.Now())
	var w bytes.Buffer
	if err := Sample(context.Background(), "dQw4w9WgXcQ", 1<<20, &w); !errors.Is(err, ErrPaused) {
		t.Fatalf("want ErrPaused without asking YouTube, got %v", err)
	}
}

func TestTheWorkerUpgradesYtDlpOnceADay(t *testing.T) {
	now := time.Unix(10_000_000, 0)
	upgrades := func(args []string) bool {
		i := slices.Index(args, "--upgrade-package")
		return i >= 0 && i+1 < len(args) && args[i+1] == "yt-dlp"
	}
	if !upgrades(uvArgs(now.Add(-25*time.Hour), now, "script")) {
		t.Error("a day after the last check, the worker should upgrade yt-dlp")
	}
	if !upgrades(uvArgs(time.Time{}, now, "script")) {
		t.Error("never checked: upgrade")
	}
	if upgrades(uvArgs(now.Add(-time.Hour), now, "script")) {
		t.Error("an hour after the last check, no upgrade")
	}
	args := uvArgs(now, now, "script")
	if args[len(args)-1] != "script" || !slices.Contains(args, "ytmusicapi=="+ytmusicapiVersion) {
		t.Errorf("args %q", args)
	}
}

func TestUpdateRefreshesYtDlp(t *testing.T) {
	args := updateArgs()
	i := slices.Index(args, "--upgrade-package")
	if i < 0 || args[i+1] != "yt-dlp" {
		t.Fatalf("update should upgrade yt-dlp: %q", args)
	}
}

func TestTheWorkerReportsVersions(t *testing.T) {
	var h workerHello
	if err := json.Unmarshal([]byte(`{"hello":true,"ytdlp":true,"catalog":true,"versions":{"yt-dlp":"2026.12.12","ytmusicapi":"1.12.4"}}`), &h); err != nil {
		t.Fatal(err)
	}
	if got := h.versionLine(); got != "yt-dlp 2026.12.12, ytmusicapi 1.12.4" {
		t.Errorf("version line %q", got)
	}
	if got := (workerHello{}).versionLine(); got != "yt-dlp not installed" {
		t.Errorf("without the worker: %q", got)
	}
}
