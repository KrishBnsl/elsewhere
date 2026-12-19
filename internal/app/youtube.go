package app

import (
	"context"
	"elsewhere/internal/audio"
	"elsewhere/internal/youtube"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os/exec"
	"runtime"
	"slices"
	"strings"
	"sync"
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
	chosen             bool // you chose it (Melisma carries on from it)
}
type discovery struct {
	bufferedID           string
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
	upNext               *remoteSong         // the next song as it stands: an album's next, or Melisma's top-ranked
	options              []remoteSong        // what Melisma may pick from when this song ends
	optionsCh            <-chan []remoteSong // updates while the radio list is measured; closed when done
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

func lookupSongs(ctx context.Context, source string, n int) []remoteSong {
	var rows []remoteSong
	err := youtube.Call(ctx, map[string]any{"op": "lookup", "url": source, "limit": n}, &rows)
	if errors.Is(err, youtube.ErrNoWorker) {
		out, _ := youtube.Command(ctx, "--flat-playlist", "--playlist-end", fmt.Sprint(n), "-j", "--", source).Output()
		for _, line := range strings.Split(string(out), "\n") {
			var s remoteSong
			if json.Unmarshal([]byte(line), &s) == nil {
				rows = append(rows, s)
			}
		}
	}
	var songs []remoteSong
	for _, s := range rows {
		if !youtube.VideoID.MatchString(s.ID) {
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

// radioOptions measures the YouTube radio list of id (or of a search for the seed) and
// returns the songs Melisma may pick from next. onBatch sees them as measuring goes.
func radioOptions(ctx context.Context, seed enginePick, id string, seen map[string]bool, ch chooser, onBatch func([]remoteSong)) []remoteSong {
	reason := "Related to your selection"
	if id == "" {
		q := strings.TrimSpace(seed.Artist + " " + seed.Title)
		if q == "" {
			return nil
		}
		hits := lookupSongs(ctx, "https://music.youtube.com/search?q="+url.QueryEscape(q), 6)
		if len(hits) == 0 {
			return nil
		}
		id = hits[0].ID
		reason = "Inspired by " + q
	}
	songs := lookupSongs(ctx, "https://music.youtube.com/watch?v="+id+"&list=RDAMVM"+id, 35)
	for i := range songs {
		songs[i].reason = reason // YouTube's reason, until Melisma gives its own
	}
	sample := func(s remoteSong) (json.RawMessage, []byte, error) { return sampleSummary(ctx, s) }
	return gatherOptions(songs, id, seed.Title, seen, ch, sample, youtube.MeasureAllowed, onBatch)
}

// Songs longer than this are mixes or compilations, not songs to play next.
const maxSongSeconds = 720

// Songs measured per song played, at most: each costs a YouTube link lookup and 1 MiB.
// Measured songs are kept, so as radio lists repeat, fewer need measuring.
const measureBudget = 12

// Songs measured at once. Most of a link lookup is yt-dlp solving YouTube's JavaScript
// challenge, so a few at a time cut the wait without more requests.
const measureAtOnce = 3

// chooser is what choosing the next song needs from Melisma.
type chooser interface {
	rankRefs(refs []string) (map[string]engineRank, error)
	measure(s remoteSong, summary json.RawMessage, wav []byte) error
	pickFrom(refs []string) (enginePick, error)
}

func refsOf(songs []remoteSong) []string {
	var refs []string
	for _, s := range songs {
		refs = append(refs, ref(s.ID))
	}
	return refs
}

// gatherOptions measures the songs in a radio list that Melisma hasn't heard, a few at
// a time (while YouTube allows it), and returns the songs it may pick from.
func gatherOptions(songs []remoteSong, id, title string, seen map[string]bool, ch chooser,
	sample func(remoteSong) (json.RawMessage, []byte, error), allowed func() bool, onBatch func([]remoteSong)) []remoteSong {
	var opts []remoteSong
	for _, s := range songs {
		if eligible(s, id, title, seen) {
			opts = append(opts, s)
		}
	}
	if ch == nil || len(opts) == 0 {
		return opts
	}
	ranks, err := ch.rankRefs(refsOf(opts))
	if err != nil {
		return opts
	}
	var todo []remoteSong
	for _, s := range opts {
		if !ranks[ref(s.ID)].Measured {
			todo = append(todo, s)
		}
	}
	todo = todo[:min(len(todo), measureBudget)]
	if onBatch != nil {
		onBatch(opts) // the list itself, so a skip before measuring can still move on
	}
	for len(todo) > 0 && allowed() {
		batch := todo[:min(measureAtOnce, len(todo))]
		todo = todo[len(batch):]
		var wg sync.WaitGroup
		for _, s := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if summary, wav, err := sample(s); err == nil {
					ch.measure(s, summary, wav)
				}
			}()
		}
		wg.Wait()
		if onBatch != nil {
			onBatch(opts)
		}
	}
	return opts
}

// topRanked is the measured song Melisma ranks highest now, with its reason, or nil.
// Ranking changes nothing, so it can follow every batch and every steer.
func topRanked(opts []remoteSong, ch chooser) *remoteSong {
	if ch == nil || len(opts) == 0 {
		return nil
	}
	ranks, err := ch.rankRefs(refsOf(opts))
	if err != nil {
		return nil
	}
	var best *remoteSong
	bestScore := 0.0
	for _, s := range opts {
		r := ranks[ref(s.ID)]
		if !r.Measured || r.Score == nil || (best != nil && *r.Score <= bestScore) {
			continue
		}
		s.Source, s.reason = "melisma", strings.Join(r.Why, " · ")
		best, bestScore = &s, *r.Score
	}
	return best
}

// chooseFrom asks Melisma for the next song among the options, when the song playing
// ends; without its choice it's YouTube's order.
func chooseFrom(opts []remoteSong, ch chooser) remoteSong {
	if len(opts) == 0 {
		return remoteSong{}
	}
	fallback := opts[0]
	fallback.Source = "youtube-radio"
	if ch == nil {
		return fallback
	}
	pick, err := ch.pickFrom(refsOf(opts))
	if err != nil {
		return fallback
	}
	for _, s := range opts {
		if ref(s.ID) == pick.Path {
			s.Source, s.reason = "melisma", strings.Join(pick.Why, " · ")
			return s
		}
	}
	return fallback
}

func eligible(s remoteSong, id, title string, seen map[string]bool) bool {
	return s.ID != id && !seen[s.ID] && s.Duration >= 60 && s.Duration <= maxSongSeconds && !strings.EqualFold(s.Title, title)
}

func (d *discovery) control(key string, value any) {
	if d.mpv != nil {
		d.mpv.set(key, value)
	}
}

func (d *discovery) follow(id string) {
	if !youtube.VideoID.MatchString(id) {
		return
	}
	if d.cancelLookup != nil {
		d.cancelLookup()
	}
	d.pending = nil
	d.upNext = nil
	d.options, d.optionsCh = nil, nil
	d.favourite = id
}

// peekNext takes the next song as soon as it's chosen, so it can be shown before it plays.
func (d *discovery) peekNext() {
	if d.upNext != nil || d.pending == nil {
		return
	}
	select {
	case song := <-d.pending:
		d.upNext = &song
	default:
	}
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
		youtube.Prefetch(d.lineup[0].ID)
		d.bufferedID = d.lineup[0].ID
		d.lineup = d.lineup[1:]
		d.pending = ch
	}
	d.receiveOptions(p)
	if d.pending == nil && d.optionsCh == nil && d.options == nil {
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
		updates := make(chan []remoteSong, measureBudget/measureAtOnce+2)
		d.optionsCh = updates
		ctx, cancel := context.WithTimeout(p.live.ctx, 150*time.Second)
		id := d.favourite
		if id == "" && p.online != nil {
			id = d.song.ID // online, the next song comes from the radio of the one playing
		}
		d.favourite = ""
		d.cancelLookup = cancel
		seen := maps.Clone(d.seen)
		choose := p.chooser()
		go func() {
			defer cancel()
			defer close(updates)
			send := func(opts []remoteSong) {
				select {
				case updates <- slices.Clone(opts):
				default:
				}
			}
			send(radioOptions(ctx, seed, id, seen, choose, send))
		}()
	}
	d.peekNext()
	if d.events != nil || p.live.paused {
		return
	}
	var song remoteSong
	switch {
	case d.pending != nil && d.upNext != nil: // an album's or your chosen next song
		song = *d.upNext
	case len(d.options) > 0: // Melisma confirms the song shown as Next, or picks now
		song = chooseFrom(d.nextChoices(), p.chooser())
		if d.cancelLookup != nil {
			d.cancelLookup()
		}
	default:
		return
	}
	{
		d.upNext, d.options, d.optionsCh = nil, nil, nil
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
	stream, err := youtube.Resolve(ctx, id)
	if err != nil || stream.Usable(ctx) != nil {
		return
	}
	entry, ended, err := m.load(ctx, stream)
	if err != nil {
		youtube.Forget(id)
		return
	}
	if sample != nil {
		go func() {
			defer sample.finish()
			youtube.FetchHead(ctx, stream, streamSampleLimit, sample)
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
				youtube.Forget(id) // the link may have expired
			}
			return
		case <-ctx.Done():
			m.stop(entry)
			return
		}
	}
}

// nextChoices is what Melisma picks from when the song ends: the song shown as Next if
// there is one (so what you saw is what plays), otherwise every option.
func (d *discovery) nextChoices() []remoteSong {
	if d.upNext != nil {
		return []remoteSong{*d.upNext}
	}
	return d.options
}

// chooser is Melisma when it can take part in choosing (protocol 2), else nil.
func (p *player) chooser() chooser {
	if p.engine != nil && p.engine.streamLearning {
		return p.engine
	}
	return nil
}

// receiveOptions takes the latest measured radio list and shows what Melisma would
// pick from it.
func (d *discovery) receiveOptions(p *player) {
	for d.optionsCh != nil {
		select {
		case opts, ok := <-d.optionsCh:
			if !ok {
				d.optionsCh = nil
				continue
			}
			d.options = opts
			p.rankNext()
		default:
			return
		}
	}
}

// prefetchLink starts fetching a song's link (replaced in tests, which stay offline).
var prefetchLink = youtube.Prefetch

// rankNext shows Melisma's current favourite among the options as Next, and starts
// fetching its link. Steering calls it so Next follows at once.
func (p *player) rankNext() {
	d := p.discovery()
	if d == nil || len(d.options) == 0 || (d.pending != nil && d.upNext != nil) {
		return
	}
	top := topRanked(d.options, p.chooser())
	if top == nil {
		return
	}
	if d.upNext == nil || d.upNext.ID != top.ID {
		prefetchLink(top.ID)
	}
	d.upNext = top
}
