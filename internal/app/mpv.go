package app

import (
	"bufio"
	"context"
	"elsewhere/internal/youtube"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// mpvPlayer is one idle mpv kept for a whole discovery session. Songs are loaded
// into it over its JSON IPC socket instead of starting a new player each time.
type mpvPlayer struct {
	ctx    context.Context
	volume int
	once   sync.Once
	err    error

	mu      sync.Mutex
	conn    net.Conn
	nextReq int
	replies map[int]chan mpvMessage
	loads   map[int]chan string // loadfile request → its entry's events
	current int                 // playlist entry now loaded, 0 when stopped
	subs    map[int]chan string // entry → "playing", then its end reason
	started map[int]bool        // entries that already reported "playing"
	closed  bool
}

type mpvMessage struct {
	Event     string          `json:"event"`
	Reason    string          `json:"reason"`
	Entry     int             `json:"playlist_entry_id"`
	RequestID int             `json:"request_id"`
	Error     string          `json:"error"`
	Data      json.RawMessage `json:"data"`
}

func newMPV(ctx context.Context, volume int) *mpvPlayer {
	return &mpvPlayer{ctx: ctx, volume: volume, replies: map[int]chan mpvMessage{}, loads: map[int]chan string{}, subs: map[int]chan string{}, started: map[int]bool{}}
}

func (m *mpvPlayer) ensure() error {
	m.once.Do(func() { m.err = m.launch() })
	return m.err
}

func (m *mpvPlayer) launch() error {
	dir, err := os.MkdirTemp("", "elsewhere-mpv-")
	if err != nil {
		return err
	}
	socket := filepath.Join(dir, "ipc")
	cmd := exec.CommandContext(m.ctx, "mpv", "--idle=yes", "--no-config", "--no-terminal", "--no-video", "--no-ytdl",
		"--cache-on-disk=no", "--network-timeout=15", "--input-ipc-server="+socket, fmt.Sprintf("--volume=%d", m.volume))
	if err := cmd.Start(); err != nil {
		os.RemoveAll(dir)
		return err
	}
	go func() { cmd.Wait(); os.RemoveAll(dir) }()
	var conn net.Conn
	for deadline := time.Now().Add(5 * time.Second); ; {
		if conn, err = net.Dial("unix", socket); err == nil {
			break
		}
		if time.Now().After(deadline) || m.ctx.Err() != nil {
			cmd.Process.Kill()
			return errors.New("mpv did not start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	m.conn = conn
	go func() { <-m.ctx.Done(); conn.Close() }()
	go m.read(conn)
	return nil
}

func (m *mpvPlayer) read(conn net.Conn) {
	lines := bufio.NewScanner(conn)
	lines.Buffer(make([]byte, 64*1024), 1<<20)
	for lines.Scan() {
		var msg mpvMessage
		if json.Unmarshal(lines.Bytes(), &msg) != nil {
			continue
		}
		m.mu.Lock()
		switch {
		case msg.Event == "" && msg.RequestID != 0:
			if events := m.loads[msg.RequestID]; events != nil {
				// Register the new entry before any of its events can be read.
				delete(m.loads, msg.RequestID)
				var data struct {
					Entry int `json:"playlist_entry_id"`
				}
				if msg.Error == "success" && json.Unmarshal(msg.Data, &data) == nil && data.Entry != 0 {
					m.current = data.Entry
					m.subs[data.Entry] = events
				}
			}
			if ch := m.replies[msg.RequestID]; ch != nil {
				delete(m.replies, msg.RequestID)
				ch <- msg
			}
		case msg.Event == "playback-restart":
			// Audio is flowing for the loaded entry (also after a seek).
			if id := m.current; id != 0 && !m.started[id] {
				m.started[id] = true
				if ch := m.subs[id]; ch != nil {
					ch <- "playing"
				}
			}
		case msg.Event == "end-file":
			if ch := m.subs[msg.Entry]; ch != nil {
				reason := msg.Reason
				if reason == "" {
					reason = "error"
				}
				ch <- reason
				delete(m.subs, msg.Entry)
				delete(m.started, msg.Entry)
			}
			if m.current == msg.Entry {
				m.current = 0
			}
		}
		m.mu.Unlock()
	}
	m.mu.Lock()
	m.closed = true
	for id, ch := range m.subs {
		ch <- "error"
		delete(m.subs, id)
	}
	for id := range m.loads {
		delete(m.loads, id)
	}
	for id, ch := range m.replies {
		ch <- mpvMessage{Error: "mpv exited"}
		delete(m.replies, id)
	}
	m.mu.Unlock()
}

// command sends one IPC command. Call with m.mu held; the reply arrives on the channel.
func (m *mpvPlayer) command(args ...any) (chan mpvMessage, error) {
	if m.closed || m.conn == nil {
		return nil, errors.New("mpv exited")
	}
	m.nextReq++
	ch := make(chan mpvMessage, 1)
	m.replies[m.nextReq] = ch
	line, _ := json.Marshal(map[string]any{"command": args, "request_id": m.nextReq})
	m.conn.SetWriteDeadline(time.Now().Add(time.Second))
	if _, err := m.conn.Write(append(line, '\n')); err != nil {
		delete(m.replies, m.nextReq)
		return nil, err
	}
	return ch, nil
}

// mpvValue quotes an option value for loadfile's option list (mpv's %length% form).
func mpvValue(v string) string { return fmt.Sprintf("%%%d%%%s", len(v), v) }

// load replaces whatever is playing with the stream. The channel reports
// "playing" once audio starts, then mpv's end reason (eof, stop, error, …).
func (m *mpvPlayer) load(ctx context.Context, s youtube.Stream) (int, <-chan string, error) {
	if err := m.ensure(); err != nil {
		return 0, nil, err
	}
	var options []string
	var extra []string
	for k, v := range s.Headers {
		if strings.EqualFold(k, "User-Agent") {
			options = append(options, "user-agent="+mpvValue(v))
		} else if !strings.ContainsAny(k+v, ",\r\n") {
			extra = append(extra, k+": "+v)
		}
	}
	if len(extra) > 0 {
		sort.Strings(extra)
		options = append(options, "http-header-fields="+mpvValue(strings.Join(extra, ",")))
	}
	events := make(chan string, 2)
	m.mu.Lock()
	ch, err := m.command("loadfile", s.URL, "replace", -1, strings.Join(options, ","))
	if err == nil {
		m.loads[m.nextReq] = events
	}
	m.mu.Unlock()
	if err != nil {
		return 0, nil, err
	}
	var reply mpvMessage
	select {
	case reply = <-ch:
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	case <-time.After(5 * time.Second):
		return 0, nil, errors.New("mpv did not answer")
	}
	if reply.Error != "success" {
		return 0, nil, errors.New("mpv: " + reply.Error)
	}
	var data struct {
		Entry int `json:"playlist_entry_id"`
	}
	if json.Unmarshal(reply.Data, &data) != nil || data.Entry == 0 {
		return 0, nil, errors.New("mpv is too old · update mpv")
	}
	return data.Entry, events, nil
}

// stop silences the entry only if it's still the one loaded, so a skip can't cut
// off the song that replaced it.
func (m *mpvPlayer) stop(entry int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if entry != 0 && m.current == entry {
		m.command("stop")
		m.current = 0
	}
}

// set changes a property such as volume or pause; it never waits for mpv.
func (m *mpvPlayer) set(key string, value any) {
	if m == nil || m.ensure() != nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.command("set_property", key, value) // the reply is buffered and dropped
}
