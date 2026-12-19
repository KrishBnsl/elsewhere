package app

import (
	"context"
	"crypto/sha256"
	"elsewhere/internal/fsutil"
	"elsewhere/internal/youtube"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

var filters = []string{"songs", "artists", "albums", "playlists"}
var questions = [][2]string{
	{"Which artists do you keep coming back to?", "Tame Impala, SZA, A. R. Rahman"},
	{"Which genres do you enjoy?", "Dream pop, jazz, Bollywood"},
	{"Which songs are your favorites?", "Radiohead – Weird Fishes, SZA – Good Days"},
	{"What moods or moments do you listen for?", "Late-night drives, focus, rainy mornings"},
}

type preferences [4]string
type catalogPage struct {
	mode, key, title string
	items            []remoteSong
	index            int
}
type catalogResult struct {
	items []remoteSong
	err   error
}
type catalog struct {
	indexer                acousticIndexer
	updates                <-chan []remoteSong
	stopResearch           context.CancelFunc
	dir, path              string
	prefs, draft           preferences
	step, filter, rotation int
	input                  string
	editing, initialized   bool
	command                bool // typing a `:` steering command
	noticeText             string
	noticeAt               time.Time
	page                   catalogPage
	back                   []catalogPage
	pending                <-chan catalogResult
	cancel                 context.CancelFunc
	seeds                  []enginePick
	message                string
	hoverID                string // song row selected since hoverSince
	hoverSince             time.Time
}

// Resolving a link takes a couple of seconds, so start on the song the cursor rests
// on. Scrolling past rows doesn't send anything.
const hoverPrefetch = 600 * time.Millisecond

func (c *catalog) prefetchSelection(now time.Time) {
	if c.step >= 0 || c.editing || c.page.index >= len(c.page.items) {
		return
	}
	row := c.page.items[c.page.index]
	if row.Kind != "song" {
		c.hoverID = ""
		return
	}
	if row.ID != c.hoverID {
		c.hoverID, c.hoverSince = row.ID, now
		return
	}
	if !c.hoverSince.IsZero() && now.Sub(c.hoverSince) >= hoverPrefetch {
		c.hoverSince = time.Time{}
		youtube.Prefetch(row.ID)
	}
}

func newCatalog(dir string) *catalog { return &catalog{dir: dir, step: -1, indexer: newIndexer()} }
func (c *catalog) stop() {
	c.stopBackground()
	if c.cancel != nil {
		c.cancel()
	}
	c.pending = nil
}

func (c *catalog) queries() []string {
	var parts [4][]string
	for i, text := range c.prefs {
		for _, s := range strings.Split(text, ",") {
			if s = strings.TrimSpace(s); s != "" {
				parts[i] = append(parts[i], s)
			}
		}
	}
	var out []string
	for j := 0; j < 12; j++ {
		for _, i := range []int{0, 2, 1, 3} {
			if j < len(parts[i]) {
				out = append(out, parts[i][(j+c.rotation)%len(parts[i])])
			}
		}
	}
	if len(out) == 0 {
		return []string{"popular songs", "indie pop", "chill music", "dance hits"}
	}
	offset := c.rotation % len(out)
	return append(out[offset:], out[:offset]...)
}

// Give every explicitly named artist a turn before the history mix. Keep
// the other three answers independent so a long artist list cannot hide them.
func (c *catalog) homeSeeds(ranked []enginePick) []enginePick {
	var out []enginePick
	seen := map[string]bool{}
	for _, i := range []int{0, 2, 1, 3} {
		var values []string
		for _, v := range strings.Split(c.prefs[i], ",") {
			v = strings.TrimSpace(v)
			if v != "" && !seen[strings.ToLower(v)] {
				values = append(values, v)
				seen[strings.ToLower(v)] = true
			}
		}
		for j := range values {
			v := values[(j+c.rotation)%len(values)]
			if i == 0 {
				out = append(out, enginePick{Artist: v, Source: "favorite"})
			} else {
				out = append(out, enginePick{Title: v, Source: [4]string{"favorite", "genre", "song", "mood"}[i]})
				break
			}
		}
	}
	if len(out) == 0 {
		return ranked[:min(len(ranked), 4)]
	}
	used := map[string]bool{}
	for _, s := range ranked {
		if len(s.Why) == 0 {
			continue
		}
		label := s.Why[0]
		if used[label] {
			continue
		}
		switch label {
		case "Based on your listening":
			s.Source = "history"
		case "From imported history":
			s.Source = "import"
		case "From your saved music":
			s.Source = "saved"
		default:
			continue
		}
		used[label] = true
		out = append(out, s)
	}
	return out
}

func (p *player) discoverySeeds() ([]enginePick, error) {
	if p.online == nil {
		return p.engine.upcoming(12)
	}
	q := p.online.queries()
	if p.engine != nil {
		var saved []string
		if likes, err := readLikes(filepath.Join(p.online.dir, "likes")); err == nil {
			for k := range likes.entries {
				saved = append(saved, k)
			}
		}
		if lists, err := readPlaylists(filepath.Join(p.online.dir, "playlists.json")); err == nil {
			for _, list := range lists {
				saved = append(saved, list.Tracks...)
			}
		}
		r, err := p.engine.request(map[string]any{"op": "upcoming", "n": 16, "preferences": q, "saved": saved})
		if err == nil && len(r.Songs) > 0 {
			return r.Songs, nil
		}
	}
	var fallback []enginePick
	for _, s := range q {
		fallback = append(fallback, enginePick{Title: s})
	}
	return fallback, nil
}

func (p *player) homeCatalog() {
	c := p.online
	c.back = nil
	c.seeds, _ = p.discoverySeeds()
	c.load(catalogPage{mode: "home", title: "For you"})
}

func (c *catalog) load(page catalogPage) {
	c.stop()
	c.page = page
	c.message = ""
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	c.cancel = cancel
	ch := make(chan catalogResult, 1)
	c.pending = ch
	seeds := c.seeds
	if page.mode == "home" {
		seeds = c.homeSeeds(seeds)
		c.rotation++
	}
	go func() {
		defer cancel()
		items, err := fetchCatalog(ctx, page.mode, page.key, seeds)
		ch <- catalogResult{items, err}
	}()
}

func fetchCatalog(ctx context.Context, mode, key string, seeds []enginePick) ([]remoteSong, error) {
	var queries []map[string]any
	for _, s := range seeds {

		queries = append(queries, map[string]any{"source": s.Source, "artist": s.Title == "" && s.Artist != "", "query": strings.TrimSpace(s.Artist + " " + s.Title), "learned": len(s.Why) > 0 && (s.Why[0] == "Based on your listening" || s.Why[0] == "From imported history" || s.Why[0] == "From your saved music")})
	}
	input, _ := json.Marshal(map[string]any{"mode": mode, "key": key, "seeds": queries})
	rows, err := runCatalog(ctx, input)
	if mode == "home" {
		rows = playableHome(rows)
	}
	return rows, err
}

// playableHome leaves hour-long compilations out of For You; albums and playlists stay.
func playableHome(rows []remoteSong) []remoteSong {
	var out []remoteSong
	for _, s := range rows {
		if s.Kind == "song" && s.Duration > maxSongSeconds {
			continue
		}
		out = append(out, s)
	}
	return out
}

func runCatalog(ctx context.Context, input []byte) ([]remoteSong, error) {
	var request map[string]any
	if err := json.Unmarshal(input, &request); err != nil {
		return nil, err
	}
	var rows []remoteSong
	err := youtube.Call(ctx, map[string]any{"op": "catalog", "req": request}, &rows)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if errors.Is(err, youtube.ErrNoWorker) || strings.HasPrefix(err.Error(), "Install ") {
			return nil, errors.New("Install uv or Python with ytmusicapi")
		}
		var syntax *json.SyntaxError
		if errors.As(err, &syntax) {
			return nil, errors.New("Unexpected catalog response")
		}
		return nil, errors.New("Could not load YouTube Music · R retries")
	}
	var items []remoteSong
	seen := map[string]bool{}
	for _, s := range rows {
		if s.Title == "" || s.ID == "" || seen[s.ID] || s.Kind == "song" && !youtube.VideoID.MatchString(s.ID) {
			continue
		}
		seen[s.ID] = true
		items = append(items, s)
	}
	return items, nil
}

func (p *player) tickCatalog() {
	c := p.online
	p.tickIndexer(time.Now())
	p.fadeNotice(time.Now())
	c.prefetchSelection(time.Now())
	if !c.initialized && p.engineReady == nil {
		c.initialized = true
		user := "guest"
		if p.engine != nil {
			user = p.engine.user
		}
		c.path = filepath.Join(c.dir, fmt.Sprintf("preferences-%x.json", sha256.Sum256([]byte(user))))
		data, err := os.ReadFile(c.path)
		if err != nil || json.Unmarshal(data, &c.prefs) != nil {
			c.step = 0
		} else {
			p.homeCatalog()
		}
	}
	select {
	case rows := <-c.updates:
		p.applyRanking(rows)
	default:
	}
	select {
	case result := <-c.pending:
		c.pending = nil
		c.page.items = result.items
		if result.err != nil {
			c.message = result.err.Error()
		} else if len(result.items) == 0 {
			c.message = "No results · try another search or category"
		} else if c.page.mode == "home" && p.engine != nil {
			c.startBackground(p.engine)
		}
	default:
	}
}

func (p *player) catalogKey(key string) bool {
	c := p.online
	if !c.initialized {
		return key != "q"
	}
	if c.step >= 0 {
		switch key {
		case "\x1b":
			if c.step > 0 {
				c.step--
				c.input = c.draft[c.step]
			} else if c.page.mode != "" {
				c.step = -1
				c.input = ""
			}
		case "\r", "\n":
			c.draft[c.step] = strings.TrimSpace(c.input)
			if c.step < 3 {
				c.step++
				c.input = c.draft[c.step]
				return true
			}
			data, _ := json.Marshal(c.draft)
			if err := fsutil.WriteFile(c.path, data); err != nil {
				c.message = err.Error()
				return true
			}
			c.step = -1
			c.input = ""
			c.prefs = c.draft
			p.homeCatalog()
		default:
			editText(&c.input, key, 320)
		}
		return true
	}
	if c.command {
		switch key {
		case "\x1b":
			c.command, c.input = false, ""
		case "\r", "\n":
			text := strings.TrimSpace(c.input)
			c.command, c.input = false, ""
			p.onlineCommand(text)
		default:
			editText(&c.input, key, 120)
		}
		return true
	}
	if c.editing {
		switch key {
		case "\x1b":
			c.editing = false
			for i, value := range filters {
				if value == c.page.mode {
					c.filter = i
				}
			}
		case "\t":
			c.filter = (c.filter + 1) % len(filters)
		case "\r", "\n":
			if q := strings.TrimSpace(c.input); q != "" {
				c.editing = false
				c.back = nil
				c.load(catalogPage{mode: filters[c.filter], key: q, title: q})
			}
		default:
			editText(&c.input, key, 256)
		}
		return true
	}
	page := &c.page
	switch key {
	case "q", "Q":
		return false
	case "/", "s":
		c.editing = true
		c.input = ""
		c.filter = 0
	case "p", "P":
		c.step = 0
		c.draft = c.prefs
		c.input = c.draft[0]
		c.message = ""
	case "h", "H":
		p.homeCatalog()
	case "r", "R":
		if page.mode == "home" {
			p.homeCatalog()
		} else {
			c.load(catalogPage{mode: page.mode, key: page.key, title: page.title})
		}
	case "\x1b", "\x1b[D":
		if n := len(c.back); n > 0 {
			c.stop()
			c.page = c.back[n-1]
			for i, value := range filters {
				if value == c.page.mode {
					c.filter = i
				}
			}
			c.back = c.back[:n-1]
			c.message = ""
		} else if page.mode != "home" {
			p.homeCatalog()
		}
	case "\t", "\x1b[C":
		if page.mode == filters[c.filter] {
			c.filter = (c.filter + 1) % len(filters)
			c.load(catalogPage{mode: filters[c.filter], key: page.key, title: page.key})
		} else {
			c.editing = true
			c.input = ""
		}
	case "\x1b[A", "k":
		page.index = max(0, page.index-1)
	case "\x1b[B", "j":
		page.index = max(0, min(len(page.items)-1, page.index+1))
	case "\r", "\n":
		if len(page.items) == 0 {
			return true
		}
		row := page.items[page.index]
		if row.Kind != "song" {
			c.back = append(c.back, *page)
			c.load(catalogPage{mode: row.Kind, title: row.Title, key: row.ID})
			return true
		}
		for _, tool := range []string{"mpv", "yt-dlp"} {
			if _, err := exec.LookPath(tool); err != nil {
				c.message = "Install " + tool + " to play songs"
				return true
			}
		}
		lineup := lineupFor(*page)
		c.indexer.offer(lineup)
		p.beginStream(c.seeds, lineup)
		if d := p.discovery(); d != nil {
			d.ordered = page.mode == "album" || page.mode == "playlist"
			if page.mode == "songs" {
				d.favourite = row.ID
			}
		}
	case " ", ">", "n":
		if p.discovery() != nil {
			p.handlePlayback(key)
		}
	case "*":
		if p.discovery() != nil {
			p.toggleLike()
		}
	case "f", "F":
		p.steerOnline("further")
	case "b", "B":
		p.steerOnline("back")
	case "S":
		p.steerOnline("surprise")
	case "d", "D":
		if d := p.discovery(); d != nil && p.steerOnline("dislike") {
			d.skip() // never again: move on now
		}
	case ":":
		if p.discovery() != nil {
			c.command, c.input = true, ""
		}
	case "x", "X":
		if p.discovery() != nil {
			p.stopStation()
		}
	case "+", "=", "-":
		delta := 5
		if key == "-" {
			delta = -5
		}
		p.volume = min(100, max(0, p.volume+delta))
		if d := p.discovery(); d != nil {
			d.control("volume", p.volume)
		}
	}
	return true
}

// steerOnline sends further, back, surprise or dislike about the song playing to Melisma.
func (p *player) steerOnline(op string) bool {
	d := p.discovery()
	if d == nil {
		return false
	}
	if p.engine == nil || !p.engine.streamLearning {
		p.notice = "Steering needs Melisma · " + p.engineStatus()
		return false
	}
	msg, err := p.engine.steer(op, ref(d.song.ID), d.position())
	if err != nil {
		p.notice = "Melisma · " + err.Error()
		return false
	}
	p.notice = msg
	p.rankNext() // Next follows the new direction at once
	return true
}

// onlineCommand runs a `:` command: drift, usual, new, surprise, toward NAME or vibe WORDS.
func (p *player) onlineCommand(text string) {
	word, rest, _ := strings.Cut(text, " ")
	rest = strings.TrimSpace(rest)
	if word == "surprise" {
		p.steerOnline("surprise")
		return
	}
	if p.engine == nil || !p.engine.streamLearning {
		p.notice = "Steering needs Melisma · " + p.engineStatus()
		return
	}
	var fields map[string]any
	switch {
	case word == "drift" || word == "usual" || word == "new":
		fields = map[string]any{"mode": word}
	case (word == "toward" || word == "to") && rest != "":
		fields = map[string]any{"to": rest}
	case word == "vibe" && rest != "":
		fields = map[string]any{"vibe": rest}
	default:
		p.notice = "Try :drift, :usual, :new, :surprise, :toward NAME or :vibe WORDS"
		return
	}
	if err := p.engine.setMode(fields); err != nil {
		p.notice = "Melisma · " + err.Error()
		return
	}
	p.notice = "Melisma · " + p.engine.mode
	p.rankNext()
}

// lineupFor is what plays from a page: an album or playlist in its order from the chosen
// song; otherwise just the chosen song, and then Melisma chooses.
func lineupFor(page catalogPage) []remoteSong {
	var lineup []remoteSong
	for _, s := range page.items[page.index:] {
		if s.Kind == "song" {
			s.reason = page.title
			s.chosen = len(lineup) == 0 // the song you picked; the rest just follow
			lineup = append(lineup, s)
		}
		if page.mode != "album" && page.mode != "playlist" {
			break
		}
	}
	return lineup
}

// Notices on the online screen fade after a few seconds.
const noticeFor = 5 * time.Second

func (p *player) fadeNotice(now time.Time) {
	c := p.online
	if p.notice == "" {
		c.noticeText = ""
		return
	}
	if p.notice != c.noticeText || c.noticeAt.IsZero() {
		c.noticeText, c.noticeAt = p.notice, now
		return
	}
	if now.Sub(c.noticeAt) > noticeFor {
		p.notice, c.noticeText = "", ""
	}
}
