package app

import (
	"context"
	"elsewhere/internal/audio"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
	"unicode"
)

type remoteSong struct {
	measured           bool
	Source             string
	External           float64
	ID, Title, Channel string
	Kind, Note         string
	Duration           float64
	reason             string
}
type discovery struct {
	bufferedID           string
	fromHome             bool
	ordered              bool
	lineup               []remoteSong
	song                 remoteSong
	started              time.Time
	elapsed              float64
	sample               *streamSample
	done                 chan struct{}
	likePending          bool
	learningErrors       chan error
	seeds                []enginePick
	index, failures      int
	seen                 map[string]bool
	favourite            string
	mpv                  *mpvPlayer
	pending              <-chan remoteSong
	events               <-chan string
	cancel, cancelLookup context.CancelFunc
	playing              bool
}

func (p *player) discovery() *discovery {
	if p.live == nil {
		return nil
	}
	return p.live.discovery
}

func (p *player) startDiscovery(arg string) {
	if arg == "off" {
		if p.discovery() != nil {
			p.stopStation()
		}
		return
	}
	if arg != "" {
		p.notice = "Use /discover or /discover off"
		return
	}
	if p.discovery() != nil {
		p.popup = true
		return
	}
	if p.inJam() {
		p.notice = "Leave the jam before discovery"
		return
	}
	if runtime.GOOS == "windows" {
		p.notice = "Discovery requires Unix sockets on Linux or macOS"
		return
	}
	if p.engine == nil {
		p.notice = "Melisma isn't ready · " + p.engineStatus()
		return
	}
	for _, name := range []string{"mpv", "yt-dlp"} {
		if _, err := exec.LookPath(name); err != nil {
			p.notice = "Discovery needs " + name + " on PATH"
			return
		}
	}
	seeds, err := p.engine.upcoming(12)
	if err != nil || len(seeds) == 0 {
		p.notice = "No Melisma picks yet · try /analyze first"
		return
	}
	p.beginStream(seeds, nil)
}

func (p *player) beginStream(seeds []enginePick, lineup []remoteSong) {
	p.leaving("choose")
	audio.Stop()
	p.stopRadio()
	p.clearLiveStation()
	p.leaveQueue()
	ctx, cancel := context.WithCancel(context.Background())
	d := &discovery{lineup: lineup, learningErrors: make(chan error, 1), seeds: seeds, seen: map[string]bool{}}
	station := radioStation{name: "Melisma Discovery", provider: "YouTube Music"}
	p.live = &liveRadio{station: station, ctx: ctx, cancel: cancel, discovery: d}
	p.active = discoveryAlbum(remoteSong{Title: "Finding music…"})
	p.playingIndex = 0
	p.state = audio.Playback{}
	p.popup = true
	p.why = nil
	p.lyricsMode = false
	p.restored, p.finished, p.expected, p.melisma, p.analysisAvailable = false, false, false, false, false
	p.notice = "Finding music from Melisma’s picks…"
	p.tickDiscovery(d)
}

func discoveryAlbum(s remoteSong) *album {
	a := &album{title: "Melisma Discovery", radio: true}
	a.tracks = []track{{source: a, title: s.Title, artist: s.Channel, path: s.ID, album: s.reason, radioFormat: "LIVE"}}
	return a
}

var videoID = regexp.MustCompile("^[a-zA-Z0-9_-]{11}$")

func ytCommand(ctx context.Context, args ...string) *exec.Cmd {
	flags := []string{"--ignore-config", "--no-progress", "--socket-timeout", "12", "--retries", "1", "--extractor-retries", "1"}
	if _, err := exec.LookPath("node"); err == nil {
		flags = append(flags, "--js-runtimes", "node")
	}
	return exec.CommandContext(ctx, "yt-dlp", append(flags, args...)...)
}

func lookupSongs(ctx context.Context, source string, n int) []remoteSong {
	var rows []remoteSong
	err := youtube.call(ctx, map[string]any{"op": "lookup", "url": source, "limit": n}, &rows)
	if errors.Is(err, errNoWorker) {
		out, _ := ytCommand(ctx, "--flat-playlist", "--playlist-end", fmt.Sprint(n), "-j", "--", source).Output()
		for _, line := range strings.Split(string(out), "\n") {
			var s remoteSong
			if json.Unmarshal([]byte(line), &s) == nil {
				rows = append(rows, s)
			}
		}
	}
	var songs []remoteSong
	for _, s := range rows {
		if !videoID.MatchString(s.ID) {
			continue
		}
		clean := func(v string) string {
			return strings.Map(func(r rune) rune {
				if unicode.IsControl(r) {
					return -1
				}
				return r
			}, v)
		}
		s.Title, s.Channel = clean(s.Title), clean(s.Channel)
		if s.Title != "" {
			songs = append(songs, s)
		}
	}
	return songs
}

func related(ctx context.Context, seed enginePick, id string, seen map[string]bool) remoteSong {
	reason := "Related to your selection"
	if id == "" {
		q := strings.TrimSpace(seed.Artist + " " + seed.Title)
		if q == "" {
			return remoteSong{}
		}
		hits := lookupSongs(ctx, "https://music.youtube.com/search?q="+url.QueryEscape(q), 6)
		if len(hits) == 0 {
			return remoteSong{}
		}
		id = hits[0].ID
		reason = "Inspired by " + q
	}
	songs := lookupSongs(ctx, "https://music.youtube.com/watch?v="+id+"&list=RDAMVM"+id, 35)
	return selectRelated(songs, id, seed.Title, reason, seen)
}

func selectRelated(songs []remoteSong, id, title, reason string, seen map[string]bool) remoteSong {
	for _, s := range songs {
		if s.ID == id || seen[s.ID] || s.Duration < 60 || s.Duration > 720 || strings.EqualFold(s.Title, title) {
			continue
		}
		s.reason = reason
		s.Source = "youtube-radio"
		return s
	}
	return remoteSong{}
}

func (d *discovery) control(key string, value any) {
	if d.mpv != nil {
		d.mpv.set(key, value)
	}
}

func (d *discovery) follow(id string) {
	if !videoID.MatchString(id) {
		return
	}
	if d.cancelLookup != nil {
		d.cancelLookup()
	}
	d.pending = nil
	d.favourite = id
}

func (d *discovery) skip() {
	if d.cancel != nil {
		d.cancel()
	}
	d.events = nil
	d.playing = false
}

func (p *player) tickDiscovery(d *discovery) {
	select {
	case err := <-d.learningErrors:
		p.notice = "Stream analysis unavailable: " + err.Error()
	default:
	}
	if d.events != nil {
		select {
		case event := <-d.events:
			if event == "playing" {
				d.playing = true
				d.elapsed = 0
				d.started = time.Time{}
				if !p.live.paused {
					d.started = time.Now()
				}
				d.failures = 0
				d.control("volume", p.volume)
				d.control("pause", p.live.paused)
				p.notice = ""
				if p.engine == nil || !p.engine.streamLearning {
					p.notice = "Session only · use the updated dhunn and a listener profile"
				} else {
					p.learnStream(d)
					if d.likePending {
						p.recordDiscovery("like")
					}
				}
			} else {
				if d.playing {
					if event == "complete" && d.position() >= 0.9*d.song.Duration {
						p.recordDiscovery("complete")
					} else {
						p.recordDiscovery("choose")
					}
				}
				if !d.playing {
					d.failures++
				}
				d.skip()
			}
		default:
		}
	}
	p.state = audio.Playback{Playing: d.playing && !p.live.paused}
	if d.failures >= 4 {
		p.stopStation()
		p.notice = "Discovery unavailable · check yt-dlp and your connection"
		return
	}
	if d.pending == nil && len(d.lineup) > 0 && d.favourite == "" {
		ch := make(chan remoteSong, 1)
		ch <- d.lineup[0]
		prefetchStream(d.lineup[0].ID)
		d.bufferedID = d.lineup[0].ID
		d.lineup = d.lineup[1:]
		d.pending = ch
	}
	if d.pending == nil {
		if len(d.seeds) == 0 {
			p.stopStation()
			return
		}
		if d.index >= len(d.seeds) {
			if p.engine != nil {
				if picks, err := p.discoverySeeds(); err == nil && len(picks) > 0 {
					d.seeds = picks
				}
			}
			d.index = 0
		}
		seed := d.seeds[d.index]
		if d.favourite == "" {
			d.index++
		}
		ch := make(chan remoteSong, 1)
		d.pending = ch
		ctx, cancel := context.WithTimeout(p.live.ctx, 45*time.Second)
		id := d.favourite
		d.favourite = ""
		d.cancelLookup = cancel
		seen := maps.Clone(d.seen)
		go func() {
			defer cancel()
			song := related(ctx, seed, id, seen)
			if song.ID != "" {
				prefetchStream(song.ID) // resolve the link while this song plays
			}
			ch <- song
		}()
	}
	if d.events != nil || p.live.paused {
		return
	}
	select {
	case song := <-d.pending:
		d.bufferedID = ""
		d.pending = nil
		if song.ID == "" {
			d.failures++
			return
		}
		d.seen[song.ID] = true
		p.active = discoveryAlbum(song)
		p.notice = "Connecting to YouTube Music…"
		if d.mpv == nil {
			d.mpv = newMPV(p.live.ctx, p.volume)
		}
		ctx, cancel := context.WithCancel(p.live.ctx)
		d.cancel = cancel
		events := make(chan string, 2)
		d.events = events
		d.song = song
		d.likePending = false
		d.done = make(chan struct{})
		d.sample = &streamSample{ready: make(chan struct{})}
		go streamSong(ctx, d.mpv, song.ID, events, d.sample, d.done)
	default:
	}
}

// Play a song through the session's mpv. The signed link comes from the resolve
// cache, which was usually filled while the previous song played. A separate ranged
// request reads the first MiB into memory for Melisma; no audio is written to disk.
func streamSong(parent context.Context, m *mpvPlayer, id string, events chan<- string, sample *streamSample, done chan struct{}) {
	outcome := "done"
	defer close(done)
	defer func() { events <- outcome }()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	startBy := time.NewTimer(60 * time.Second)
	defer startBy.Stop()
	go func() {
		select {
		case <-startBy.C:
			cancel()
		case <-ctx.Done():
		}
	}()
	stream, err := resolveStream(ctx, id)
	if err != nil || stream.usable(ctx) != nil {
		return
	}
	entry, ended, err := m.load(ctx, stream)
	if err != nil {
		forgetStream(id)
		return
	}
	if sample != nil {
		go func() {
			defer sample.finish()
			fetchHead(ctx, stream, streamSampleLimit, sample)
		}()
	}
	for {
		select {
		case event := <-ended:
			switch event {
			case "playing":
				startBy.Stop()
				events <- "playing"
				continue
			case "eof":
				outcome = "complete"
			case "error":
				forgetStream(id) // the link may have expired
			}
			return
		case <-ctx.Done():
			m.stop(entry)
			return
		}
	}
}
