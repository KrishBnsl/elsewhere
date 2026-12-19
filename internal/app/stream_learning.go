package app

import (
	"bytes"
	"context"
	"elsewhere/internal/melisma"
	"encoding/json"
	"errors"
	"os/exec"
	"strconv"
	"sync"
	"time"
)

// Keep only the beginning of the compressed stream, in memory. Never block
// playback on analysis. The sample is one ranged request for the first MiB.
type streamSample struct {
	mu    sync.Mutex
	data  []byte
	ready chan struct{}
	once  sync.Once
}

const streamSampleLimit = 1 << 20

func (s *streamSample) Write(b []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.data) < streamSampleLimit {
		s.data = append(s.data, b[:min(len(b), streamSampleLimit-len(s.data))]...)
		if len(s.data) == streamSampleLimit {
			s.finish()
		}
	}
	return len(b), nil
}

// finish marks the sample complete, even when the song was shorter than the limit.
func (s *streamSample) finish() { s.once.Do(func() { close(s.ready) }) }

func (s *streamSample) analyze(done <-chan struct{}) (json.RawMessage, error) {
	select {
	case <-s.ready:
	case <-done:
	case <-time.After(25 * time.Second):
	}
	s.mu.Lock()
	data := s.data
	s.mu.Unlock()
	return inspectStream(data)
}

// Songs are measured from 20 s in, past the intro: a 1 MiB sample holds about 65 s.
// In tests this matched the full track's features better than the first 45 s did.
const sampleStart = 20

// sampleWindow decodes 45 s from sampleStart, or from the start when the sample is too
// short for that (a short song, or a higher bitrate).
func sampleWindow(decode func(start int) []byte) []byte {
	if wav := decode(sampleStart); len(wav) >= 20*22050*2 {
		return wav
	}
	return decode(0)
}

// decodeArgs are ffmpeg's arguments for 45 s of mono 22.05 kHz WAV from start seconds.
func decodeArgs(start int) []string {
	args := []string{"-nostdin", "-v", "error", "-protocol_whitelist", "pipe", "-i", "pipe:0"}
	if start > 0 {
		args = append(args, "-ss", strconv.Itoa(start))
	}
	return append(args, "-t", "45", "-vn", "-ac", "1", "-ar", "22050", "-f", "wav", "pipe:1")
}

func inspectStream(data []byte) (json.RawMessage, error) {
	return inspectContext(context.Background(), data)
}
func inspectContext(parent context.Context, data []byte) (json.RawMessage, error) {
	path, err := melisma.Command()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, 25*time.Second)
	defer cancel()
	wav := sampleWindow(func(start int) []byte {
		// Truncated containers can report EOF even with enough decoded samples.
		decode := exec.CommandContext(ctx, "ffmpeg", decodeArgs(start)...)
		decode.Stdin = bytes.NewReader(data)
		out, _ := decode.Output()
		return out
	})
	if len(wav) < 5*22050*2 {
		return nil, errors.New("too little stream audio")
	}
	inspect := exec.CommandContext(ctx, path, "inspect", "--json", "/dev/stdin")
	inspect.Stdin = bytes.NewReader(wav)
	raw, err := inspect.Output()
	if err != nil {
		return nil, err
	}
	var result struct{ Summary json.RawMessage }
	if err = json.Unmarshal(raw, &result); err != nil || len(result.Summary) == 0 {
		return nil, errors.New("no DSP summary")
	}
	return result.Summary, nil
}

func (e *engine) streamEvent(song remoteSong, event string, pos float64, summary json.RawMessage) error {
	var reply engineReply
	err := e.call(map[string]any{"op": "stream", "event": event, "source": song.Source, "id": song.ID, "title": song.Title, "artist": song.Channel, "duration": song.Duration, "pos": pos, "summary": summary}, &reply)
	if err != nil {
		return err
	}
	if !reply.OK {
		return errors.New(reply.Error)
	}
	return nil
}

func (d *discovery) position() float64 {
	pos := d.elapsed
	if !d.started.IsZero() {
		pos += time.Since(d.started).Seconds()
	}
	if d.song.Duration <= 0 {
		return pos
	}
	return min(pos, d.song.Duration)
}

func (p *player) recordDiscovery(event string) {
	d := p.discovery()
	if d == nil || !d.playing || p.engine == nil || !p.engine.streamLearning {
		return
	}
	pos := d.position()
	if event == "complete" && d.song.Duration > 0 {
		pos = d.song.Duration
	}
	if err := p.engine.streamEvent(d.song, event, pos, nil); err != nil {
		p.notice = "Melisma couldn't save stream feedback: " + err.Error()
	}
}

func (p *player) learnStream(d *discovery) {
	e := p.engine
	if e == nil || !e.streamLearning || d.sample == nil {
		return
	}
	p.recordDiscovery("play")
	e.streamJobs.Add(1)
	go func(song remoteSong, sample *streamSample, done <-chan struct{}) {
		defer e.streamJobs.Done()
		summary, err := sample.analyze(done)
		if err == nil {
			err = e.streamEvent(song, "features", 0, summary)
		}
		if err != nil {
			select {
			case d.learningErrors <- err:
			default:
			}
		}
	}(d.song, d.sample, d.done)
}
