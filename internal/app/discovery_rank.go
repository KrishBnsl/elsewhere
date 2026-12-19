package app

import (
	"bytes"
	"context"
	"elsewhere/internal/youtube"
	"encoding/json"
	"sort"
	"strings"
	"time"
)

type candidateScore struct {
	ID     string
	Score  float64
	Cached bool
}

func (e *engine) rank(songs []remoteSong) (map[string]candidateScore, error) {
	var refs []string
	for _, s := range songs {
		refs = append(refs, ref(s.ID))
	}
	ranks, err := e.rankRefs(refs)
	if err != nil {
		return nil, err
	}
	out := map[string]candidateScore{}
	for _, s := range songs {
		r := ranks[ref(s.ID)]
		score := candidateScore{ID: s.ID, Cached: r.Measured}
		if r.Score != nil {
			score.Score = *r.Score
		}
		out[s.ID] = score
	}
	return out, nil
}

// sampleSummary measures a song: one bounded ranged request, held in memory, through
// `dhunn inspect`. The link is shared with playback.
func sampleSummary(ctx context.Context, s remoteSong) (json.RawMessage, error) {
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var head bytes.Buffer
	if err := youtube.Sample(ctx, s.ID, streamSampleLimit, &head); err != nil {
		return nil, err
	}
	return inspectContext(ctx, head.Bytes())
}

// preview measures a song from For You in the background.
func preview(ctx context.Context, s remoteSong, e *engine) error {
	summary, err := sampleSummary(ctx, s)
	if err != nil {
		return err
	}
	return e.measure(s, summary)
}

// Reserve one slot per favorite and interleave new artists. The remainder
// competes on learned scores, limiting runs from the same provider.
func blend(songs []remoteSong, scores map[string]candidateScore) []remoteSong {
	var anchors, pool []remoteSong
	seen, names := map[string]bool{}, map[string]bool{}
	for _, s := range songs {
		if seen[s.ID] {
			continue
		}
		seen[s.ID] = true
		s.measured = scores[s.ID].Cached
		if s.Source == "favorite" && !names[s.Note] {
			anchors = append(anchors, s)
			names[s.Note] = true
		} else {
			pool = append(pool, s)
		}
	}
	sort.SliceStable(pool, func(i, j int) bool { return scores[pool[i].ID].Score > scores[pool[j].ID].Score })
	var result []remoteSong
	used := map[string]int{}
	for len(pool)+len(anchors) > 0 {
		if len(anchors) > 0 && (len(result)%2 == 0 || len(pool) == 0) {
			result = append(result, anchors[0])
			anchors = anchors[1:]
			continue
		}
		best := 0
		value := -1e9
		for i, s := range pool {
			score := scores[s.ID].Score - 0.10*float64(used[s.Source])
			if s.Source == "favorite" && len(anchors) > 0 {
				score -= 1
			}
			if len(result) > 0 && result[len(result)-1].Channel == s.Channel {
				score -= 0.5
			}
			if score > value {
				best, value = i, score
			}
		}
		used[pool[best].Source]++
		result = append(result, pool[best])
		pool = append(pool[:best], pool[best+1:]...)
	}
	return result
}

func (c *catalog) stopBackground() {
	if c.stopResearch != nil {
		c.stopResearch()
		c.stopResearch = nil
	}
	c.updates = nil
}

func (c *catalog) startBackground(e *engine) {
	c.stopBackground()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	c.stopResearch = cancel
	ch := make(chan []remoteSong, 4)
	c.updates = ch
	initial := append([]remoteSong(nil), c.page.items...)
	rotation := c.rotation
	e.streamJobs.Add(1)
	go func() {
		defer e.streamJobs.Done()
		defer cancel()
		var favorites []remoteSong
		seen := map[string]bool{}
		for _, s := range initial {
			if s.Source == "favorite" && !seen[s.Note] {
				favorites = append(favorites, s)
				seen[s.Note] = true
			}
		}
		if len(favorites) == 0 {
			favorites = initial[:min(4, len(initial))]
		}
		seed := favorites[(int(time.Now().Unix()/3600)+rotation)%len(favorites)]
		// For duets, use the named favorite rather than the first listed performer.
		artist := strings.Split(seed.Channel, ",")[0]
		if seed.Source == "favorite" {
			for _, credit := range strings.Split(seed.Channel, ",") {
				if strings.EqualFold(strings.TrimSpace(credit), seed.Note) {
					artist = seed.Note
					break
				}
			}
		}
		refresh := func(songs []remoteSong) {
			if ctx.Err() != nil {
				return
			}
			scores, _ := e.rank(songs)
			select {
			case ch <- blend(songs, scores):
			case <-ctx.Done():
			}
		}
		refresh(initial)
		enrichCtx, stop := context.WithTimeout(ctx, 48*time.Second)
		defer stop()
		input, _ := json.Marshal(map[string]any{"mode": "enrich", "seed": map[string]string{"id": seed.ID, "title": seed.Title, "artist": artist}})
		rows, _ := runCatalog(enrichCtx, input)
		if len(rows) > 0 {
			refresh(append(initial, rows...))
		}
	}()
}

func (p *player) applyRanking(rows []remoteSong) {
	c := p.online
	if c.page.mode != "home" || len(rows) == 0 {
		return
	}
	selected := c.page.items[c.page.index].ID
	for i, s := range rows {
		if s.ID == selected {
			c.page.index = i
			break
		}
	}
	c.page.items = rows
	c.indexer.offer(rows)
	if d := p.discovery(); d != nil && d.fromHome {
		// Only reorder unplayed tracks. Keep the currently buffered next song.
		var future []remoteSong
		for _, s := range rows {
			if !d.seen[s.ID] && s.ID != d.bufferedID {
				future = append(future, s)
			}
		}
		d.lineup = future
	}
}
