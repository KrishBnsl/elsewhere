package app

import (
	"elsewhere/internal/youtube"
	"fmt"
	"strings"
	"unicode/utf8"
)

func inputTail(text string, width int) string {
	for textWidth(text) > width && len(text) > 0 {
		_, n := utf8.DecodeRuneInString(text)
		text = text[n:]
	}
	return text + "█"
}

func (p *player) catalogFrame(w, h int) []string {
	c := p.online
	th := activeTheme
	base, bar := th.screen+amber, th.panel+amber
	rows := make([]string, h)
	put := func(y int, parts ...seg) { rows[y] = line(w, base, parts...) + reset }
	for i := range rows {
		put(i)
	}
	badge := "Melisma · starting"
	if p.engine != nil {
		badge = "Melisma  /  " + p.engine.user
	} else if c.initialized {
		badge = "Session only"
	}
	if c.indexer.added > 0 {
		badge = fmt.Sprintf("DSP +%d  ·  %s", c.indexer.added, badge)
	}
	rows[0] = spread(w, bar, []seg{{" ◆ ELSEWHERE  ", accent + bold}, {"YouTube Music", amber}}, []seg{{badge + "  ", dim}}) + reset
	if !c.initialized {
		put(3, seg{"  Opening your profile…", dim})
		return rows
	}
	if c.step >= 0 {
		y := max(2, (h-10)/2)
		put(y, seg{"  YOUR TASTE    ", accent + bold}, seg{fmt.Sprintf("%d / 4", c.step+1), dim})
		put(y+2, seg{"  " + questions[c.step][0], amber + bold})
		put(y+3, seg{"  e.g. " + questions[c.step][1], muted})
		put(y+5, seg{"  › ", accent}, seg{inputTail(c.input, w-6), amber})
		put(y+6, seg{"  " + strings.Repeat(th.box.h, w-4), border})
		put(y+7, seg{"  Separate answers with commas. Blank skips.", dim})
		put(h-3, seg{"  Saved locally. Searches go to YouTube Music.", muted})
		put(h-2, seg{"  " + c.message, accent})
		rows[h-1] = keyHints(w, bar, "Enter", "Continue", "Esc", "Back", "Ctrl+C", "Quit") + reset
		return rows
	}
	page := c.page
	if c.editing {
		put(1, seg{"  / ", accent}, seg{inputTail(c.input, w-6), amber})
	} else if c.command {
		put(1, seg{"  : ", accent}, seg{inputTail(c.input, w-6), amber})
	} else {
		rows[1] = spread(w, base, []seg{{"  " + page.title, bold + amber}}, []seg{{"/  Search  ", accent}}) + reset
	}
	if c.editing || page.mode == filters[c.filter] {
		var tabs []seg
		for i, label := range filters {
			style := muted
			if i == c.filter {
				style = bold + accent
				label = "[" + label + "]"
			}
			tabs = append(tabs, seg{"  " + label, style})
		}
		put(2, tabs...)
	} else if page.mode == "home" {
		label := "Recommended by Melisma"
		if p.engine == nil {
			label = "From your preferences"
		}
		n := 0
		for _, s := range page.items {
			if s.measured {
				n++
			}
		}
		if n > 0 {
			label += fmt.Sprintf("  ·  %d analyzed", n)
		}
		put(2, seg{"  " + label, dim}, seg{"    P  Edit taste", accent})
	} else {
		put(2, seg{"  " + strings.ToUpper(page.mode), accent}, seg{"    Esc  Back", dim})
	}
	put(3, seg{strings.Repeat(th.box.h, w), border})
	count := h - 9
	first := max(0, min(page.index-count/2, len(page.items)-count))
	if c.pending != nil {
		put(5, seg{"  Finding music…", dim})
	}
	for n := 0; n < count && first+n < len(page.items); n++ {
		i := first + n
		s := page.items[i]
		mark := "  "
		if t := p.current(); t != nil && t.path == s.ID {
			mark = "▶ "
		}
		tail := s.Kind + " ›"
		if s.Kind == "song" {
			tail = clock(s.Duration)
			if s.Duration <= 0 {
				tail = "Play"
			}
		}
		style, sub := base, dim
		if i == page.index {
			style = selected
			sub = selected
			mark = "› "
		}
		name := cell(fit(s.Title, (w-15)*3/5), (w-15)*3/5)
		artist := cell(fit(s.Channel, w-15-textWidth(name)), w-15-textWidth(name))
		rows[4+n] = line(w, style, seg{" " + mark + name, bold}, seg{"  " + artist, sub}, seg{fmt.Sprintf("%9s", tail), sub}) + reset
	}
	note := c.message
	if note == "" && len(page.items) > 0 {
		s := page.items[page.index]
		note = fmt.Sprintf("%d / %d   %s", page.index+1, len(page.items), s.Title)
		if s.Note != "" {
			if s.measured {
				note += "  ·  DSP"
			}
			note += "   ·   " + s.Source + " / " + s.Note
		}
	}
	if youtube.Stale() && c.message == "" {
		note = "YouTube changed something · run elsewhere update"
	}
	if p.engine == nil && p.engineErr != "" && c.message == "" {
		note = "Melisma · " + p.engineErr
	}
	put(h-5, seg{"  " + note, muted})
	put(h-4, seg{strings.Repeat(th.box.h, w), border})
	if d := p.discovery(); d != nil && d.playing {
		switch {
		case d.upNext != nil && d.upNext.ID != "":
			next := d.upNext.Title + " — " + d.upNext.Channel
			if d.upNext.reason != "" {
				next += " · " + d.upNext.reason
			}
			put(h-4, seg{"  Next  ", accent}, seg{fit(next, max(0, w-10)) + " ", dim})
		case d.pending != nil || d.optionsCh != nil:
			put(h-4, seg{"  Next  ", accent}, seg{"finding the next song…", dim})
		}
	}
	if d := p.discovery(); d != nil {
		label := "▶"
		if p.live.paused {
			label = "Ⅱ"
		} else if !d.playing {
			label = "…"
		}
		rows[h-3] = spread(w, base, []seg{{"  " + label + "  ", accent}, {fit(d.song.Title, w/2), bold}, {"  " + fit(strings.TrimSuffix(d.song.Channel+" · "+d.song.reason, " · "), max(0, w/2-20)), dim}}, []seg{{fmt.Sprintf("%d%%  ", p.volume), amber}}) + reset
		if p.notice != "" {
			put(h-2, seg{"  " + p.notice, accent})
		} else {
			pos := d.position()
			put(h-2, seg{"  " + clock(pos) + " ", dim}, raw(progressBar(pos, d.song.Duration, w-17)), seg{" " + clock(d.song.Duration), dim})
		}
	} else {
		put(h-3, seg{"  " + p.notice, accent})
		put(h-2, seg{"  ↑↓ Move   Enter Play or open   Tab Category   H Home   R Refresh", dim})
	}
	hints := []string{"/", "Search", "P", "Taste", "Esc", "Back", "Q", "Quit"}
	if p.discovery() != nil {
		hints = []string{"Space", "Pause", ">", "Skip", "*", "Like", "F/B", "Further/Back", "S", "Surprise", "D", "Never", ":", "Mode", "/", "Search", "H", "For You", "X", "Stop", "Q", "Quit"}
	}
	if c.command {
		hints = []string{"Enter", "Steer", "Esc", "Cancel"}
	}
	if c.editing {
		hints = []string{"Tab", "Category", "Enter", "Search", "Esc", "Cancel"}
	}
	rows[h-1] = keyHints(w, bar, hints...) + reset
	return rows
}
