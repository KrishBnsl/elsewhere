package app

import (
	"context"
	"elsewhere/internal/youtube"
	"os"
	"strconv"
	"time"
)

// The player owns this queue. A catalog navigation only cancels page lookups.
type acousticIndexer struct {
	interval        time.Duration
	queue           []remoteSong
	known           map[string]bool
	retry           map[string]time.Time
	next, refill    time.Time
	lastSeed        string
	current         string
	added, failures int
	cancel          context.CancelFunc
	pending         <-chan indexResult
}
type indexResult struct {
	id         string
	cached     []string
	more       []remoteSong
	err        error
	canceled   bool
	ranking    []remoteSong
	generation int
}

func newIndexer() acousticIndexer {
	interval := 30 * time.Second
	if seconds, err := strconv.Atoi(os.Getenv("ELSEWHERE_PREVIEW_SECONDS")); err == nil && seconds >= 10 && seconds <= 3600 {
		interval = time.Duration(seconds) * time.Second
	}
	if os.Getenv("ELSEWHERE_PREVIEWS") == "off" {
		interval = 0
	}
	return acousticIndexer{interval: interval, known: map[string]bool{}, retry: map[string]time.Time{}}
}

func (a *acousticIndexer) offer(rows []remoteSong) {
	if a.interval == 0 {
		return
	}
	// Prioritize the latest ranking without losing older candidates.
	q := make([]remoteSong, 0, 512)
	seen := map[string]bool{}
	for _, list := range [][]remoteSong{rows, a.queue} {
		for _, s := range list {
			if s.measured {
				a.known[s.ID] = true
			}
			if seen[s.ID] || a.known[s.ID] || !youtube.VideoID.MatchString(s.ID) || s.Duration < 45 || s.Duration > 720 {
				continue
			}
			seen[s.ID] = true
			q = append(q, s)
			if len(q) == 512 {
				a.queue = q
				return
			}
		}
	}
	a.queue = q
}

func (a *acousticIndexer) interrupt() {
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
}

func (a *acousticIndexer) batch(now time.Time, buffered string) []remoteSong {
	var rows []remoteSong
	for _, s := range a.queue {
		if s.ID == buffered || a.known[s.ID] || now.Before(a.retry[s.ID]) {
			continue
		}
		rows = append(rows, s)
		if len(rows) == 32 {
			break
		}
	}
	return rows
}

func (p *player) tickIndexer(now time.Time) {
	c := p.online
	a := &c.indexer
	if a.interval == 0 {
		return
	}
	d := p.discovery()
	// While the next song is being chosen, its radio list gets YouTube to itself.
	choosing := d != nil && d.pending != nil && d.upNext == nil
	active := d != nil && d.playing && !p.live.paused && p.engine != nil && !choosing
	if !active || a.current != d.song.ID {
		a.interrupt()
		a.current = ""
		if active {
			a.current = d.song.ID
			a.known[a.current] = true // normal playback supplies this vector
			a.next = maxTime(a.next, now.Add(5*time.Second))
		}
	}
	if a.pending != nil {
		select {
		case result := <-a.pending:
			a.pending = nil
			a.interrupt()
			for _, id := range result.cached {
				a.known[id] = true
			}
			switch {
			case result.canceled:
			case result.err != nil:
				a.failures = min(5, a.failures+1)
				a.next = maxTime(a.next, now.Add(time.Second*time.Duration(5<<a.failures)))
				if result.id != "" {
					a.retry[result.id] = now.Add(30 * time.Minute)
				}
			case result.id != "":
				a.known[result.id] = true
				a.added++
				a.failures = 0
				if c.page.mode == "home" && c.rotation == result.generation && len(result.ranking) == len(c.page.items) && len(result.ranking) > 0 {
					p.applyRanking(result.ranking)
				}
			case result.more != nil:
				a.offer(result.more)
			case len(result.cached) > 0:
				// All candidates were already indexed. No bandwidth was used.
				if active && a.current != "" {
					a.next = now
				}
			default:
				a.refill = now.Add(time.Minute)
			}
		default:
			return
		}
	}
	if !active || now.Before(a.next) {
		return
	}
	batch := a.batch(now, d.bufferedID)
	if len(batch) == 0 && now.Before(a.refill) {
		return
	}
	var home []remoteSong
	if c.page.mode == "home" {
		home = append([]remoteSong(nil), c.page.items...)
	}
	generation := c.rotation
	e := p.engine
	seed := d.song.ID
	if len(batch) == 0 {
		// If the current radio mix is exhausted, branch out from a neighbor.
		if a.lastSeed == seed && len(a.queue) > 0 {
			seed = a.queue[len(a.queue)-1].ID
		}
		a.lastSeed = seed
	}
	ctx, cancel := context.WithTimeout(p.live.ctx, 60*time.Second)
	a.cancel = cancel
	ch := make(chan indexResult, 1)
	a.pending = ch
	e.streamJobs.Add(1)
	go func() {
		defer e.streamJobs.Done()
		defer cancel()
		res := indexResult{generation: generation}
		defer func() { res.canceled = ctx.Err() == context.Canceled; ch <- res }()
		if len(batch) == 0 {
			// Continue after the current recommendation pool has been exhausted.
			res.more = lookupSongs(ctx, "https://music.youtube.com/watch?v="+seed+"&list=RDAMVM"+seed, 50)
			return
		}
		scores, err := e.rank(batch)
		if err != nil {
			res.err = err
			return
		}
		for _, s := range batch {
			if scores[s.ID].Cached {
				res.cached = append(res.cached, s.ID)
				continue
			}
			res.id = s.ID
			res.err = preview(ctx, s, e)
			if res.err == nil && len(home) > 0 && ctx.Err() == nil {
				if updated, err := e.rank(home); err == nil {
					res.ranking = blend(home, updated)
				}
			}
			return
		}
	}()
	// Throttle network work, not local cache hits.
	if len(batch) == 0 {
		a.refill = now.Add(time.Minute)
	} else {
		a.next = now.Add(a.interval)
	}
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
