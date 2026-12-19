package youtube

import (
	"context"
	"errors"
	"io"
	"strings"
	"sync"
	"time"
)

// ErrPaused means measuring is paused because YouTube asked for a sign-in.
var ErrPaused = errors.New("YouTube asked for a sign-in; measuring is paused")

// After a bot check, measuring (the unusual traffic) stops for a while. Playback goes on.
const botPause = 15 * time.Minute

// This many failed link lookups in a row usually mean yt-dlp needs updating.
const staleAfter = 3

// health is what recent link lookups say about YouTube.
type health struct {
	pausedUntil time.Time
	failures    int
}

var (
	stateMu sync.Mutex
	state   health
)

// IsBotCheck reports whether err is YouTube asking to sign in or prove it isn't a bot.
func IsBotCheck(err error) bool {
	if err == nil {
		return false
	}
	m := strings.ReplaceAll(strings.ToLower(err.Error()), "’", "'")
	return strings.Contains(m, "not a bot") || strings.Contains(m, "please sign in") ||
		strings.Contains(m, "sign in to confirm")
}

func (h *health) note(err error, now time.Time) {
	switch {
	case err == nil:
		h.failures = 0
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded), errors.Is(err, ErrNoWorker):
	case IsBotCheck(err):
		h.pausedUntil = now.Add(botPause)
	default:
		h.failures++
	}
}

func (h *health) measureAllowed(now time.Time) bool { return !now.Before(h.pausedUntil) }

func (h *health) stale() bool { return h.failures >= staleAfter }

func note(err error) {
	stateMu.Lock()
	state.note(err, time.Now())
	stateMu.Unlock()
}

// MeasureAllowed reports whether samples may be fetched now (false after a bot check).
func MeasureAllowed() bool {
	stateMu.Lock()
	defer stateMu.Unlock()
	return state.measureAllowed(time.Now())
}

// Stale reports whether recent link lookups keep failing, which usually means YouTube
// changed something and yt-dlp needs updating.
func Stale() bool {
	stateMu.Lock()
	defer stateMu.Unlock()
	return state.stale()
}

// Sample reads up to limit bytes from the start of a song's audio into w, unless
// measuring is paused.
func Sample(ctx context.Context, id string, limit int64, w io.Writer) error {
	if !MeasureAllowed() {
		return ErrPaused
	}
	if !VideoID.MatchString(id) {
		return errors.New("invalid video")
	}
	s, err := Resolve(ctx, id)
	if err != nil {
		return err
	}
	if err := FetchHead(ctx, s, limit, w); err != nil {
		Forget(id)
		return err
	}
	return nil
}
