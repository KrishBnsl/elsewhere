// Package youtube is everything Elsewhere knows about YouTube Music: one Python worker
// (ytmusicapi and yt-dlp) for listings and stream links, a cache of links, and ranged
// reads of the audio. The rest of the player sees songs, video IDs and links.
package youtube

import (
	"bufio"
	"context"
	"elsewhere/internal/melisma"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"
)

//go:embed worker.py
var workerScript string

//go:embed catalog.py
var catalogScript string

//go:embed providers.py
var providersScript string

// One Python process serves every YouTube request for the whole session: catalog
// pages, related mixes and stream URLs. Starting yt-dlp or ytmusicapi costs seconds,
// and the warm process keeps the player JavaScript and HTTPS connections between songs.
type ytWorker struct {
	mu      sync.Mutex
	in      io.WriteCloser
	next    int
	waiting map[int]chan workerReply
	ready   chan struct{} // closed once hello arrives or start fails
	hello   workerHello
	err     error // why the worker isn't available
	retry   time.Time
}

type workerHello struct {
	Hello   bool `json:"hello"`
	YTDLP   bool `json:"ytdlp"`
	Catalog bool `json:"catalog"`
}

type workerReply struct {
	ID     int             `json:"id"`
	OK     bool            `json:"ok"`
	Error  string          `json:"error"`
	Result json.RawMessage `json:"result"`
}

var worker = &ytWorker{}

// ErrNoWorker means the request should use the yt-dlp command instead.
var ErrNoWorker = errors.New("YouTube worker unavailable")

func workerCommand() (*exec.Cmd, error) {
	script := providersScript + "\n" + catalogScript + "\n" + workerScript
	if _, err := exec.LookPath("uv"); err == nil {
		return exec.Command("uv", "run", "--quiet", "--no-config", "--no-project", "--with", "ytmusicapi==1.12.4", "--with", "yt-dlp[default]", "python", "-I", "-c", script), nil
	}
	if _, err := exec.LookPath("python3"); err == nil {
		return exec.Command("python3", "-c", script), nil
	}
	return nil, errors.New("Install uv or Python with ytmusicapi")
}

// start launches the worker if none is running. Call with w.mu held.
func (w *ytWorker) start() {
	if w.ready != nil || time.Now().Before(w.retry) {
		return
	}
	ready := make(chan struct{})
	w.ready, w.err, w.hello = ready, nil, workerHello{}
	w.waiting = map[int]chan workerReply{}
	cmd, err := workerCommand()
	var out io.ReadCloser
	if err == nil {
		if log := melisma.LogFile("youtube.log"); log != nil {
			cmd.Stderr = log
		}
		w.in, err = cmd.StdinPipe()
	}
	if err == nil {
		out, err = cmd.StdoutPipe()
	}
	if err == nil {
		err = cmd.Start()
	}
	if err != nil {
		w.fail(ready, err)
		return
	}
	go w.read(cmd, out, ready)
}

// fail marks the worker unusable for a while and wakes every waiting request.
func (w *ytWorker) fail(ready chan struct{}, err error) {
	if w.ready != ready {
		return
	}
	w.err = err
	w.retry = time.Now().Add(15 * time.Second)
	for id, ch := range w.waiting {
		ch <- workerReply{ID: id, Error: err.Error()}
	}
	w.waiting = nil
	w.ready = nil
	if w.in != nil {
		w.in.Close()
		w.in = nil
	}
	select {
	case <-ready:
	default:
		close(ready)
	}
}

func (w *ytWorker) read(cmd *exec.Cmd, out io.Reader, ready chan struct{}) {
	lines := bufio.NewScanner(out)
	lines.Buffer(make([]byte, 64*1024), 32<<20)
	greeted := false
	for lines.Scan() {
		if !greeted {
			var hello workerHello
			if json.Unmarshal(lines.Bytes(), &hello) != nil || !hello.Hello {
				continue
			}
			greeted = true
			w.mu.Lock()
			if w.ready == ready {
				w.hello = hello
				close(ready)
			}
			w.mu.Unlock()
			continue
		}
		var reply workerReply
		if json.Unmarshal(lines.Bytes(), &reply) != nil {
			continue
		}
		w.mu.Lock()
		if ch, ok := w.waiting[reply.ID]; ok && w.ready == ready {
			delete(w.waiting, reply.ID)
			ch <- reply
		}
		w.mu.Unlock()
	}
	err := cmd.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	if !greeted {
		if err == nil {
			err = errors.New("exited")
		}
		w.fail(ready, fmt.Errorf("Install uv or Python with ytmusicapi (worker %v)", err))
		return
	}
	w.fail(ready, errors.New("YouTube worker stopped"))
}

// call sends one request and decodes its result into out.
func (w *ytWorker) call(ctx context.Context, request map[string]any, out any) error {
	w.mu.Lock()
	w.start()
	ready := w.ready
	err := w.err
	w.mu.Unlock()
	if ready == nil {
		return fmt.Errorf("%w: %v", ErrNoWorker, err)
	}
	select {
	case <-ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	w.mu.Lock()
	if w.ready != ready || w.in == nil {
		err := w.err
		w.mu.Unlock()
		return fmt.Errorf("%w: %v", ErrNoWorker, err)
	}
	op, _ := request["op"].(string)
	if (op == "resolve" || op == "lookup") && !w.hello.YTDLP {
		w.mu.Unlock()
		return fmt.Errorf("%w: yt_dlp module missing", ErrNoWorker)
	}
	if op == "catalog" && !w.hello.Catalog {
		w.mu.Unlock()
		return errors.New("Install uv or Python with ytmusicapi")
	}
	w.next++
	id := w.next
	ch := make(chan workerReply, 1)
	w.waiting[id] = ch
	request["id"] = id
	line, _ := json.Marshal(request)
	_, err = w.in.Write(append(line, '\n'))
	w.mu.Unlock()
	if err != nil {
		w.mu.Lock()
		w.fail(ready, err)
		w.mu.Unlock()
	}
	select {
	case reply := <-ch:
		if !reply.OK {
			return errors.New(reply.Error)
		}
		if out == nil {
			return nil
		}
		return json.Unmarshal(reply.Result, out)
	case <-ctx.Done():
		// The worker still answers; the reply is dropped.
		w.mu.Lock()
		if w.waiting != nil {
			delete(w.waiting, id)
		}
		w.mu.Unlock()
		return ctx.Err()
	}
}

// warm starts the worker early so the first song doesn't pay for it.
func (w *ytWorker) warm() {
	w.mu.Lock()
	w.start()
	w.mu.Unlock()
}

// Stream is a signed, short-lived audio link. It never touches disk.
type Stream struct {
	URL      string            `json:"url"`
	Headers  map[string]string `json:"headers"`
	Duration float64           `json:"duration"`
	// YouTube refuses a new link (403) until this Unix time, a few seconds out.
	AvailableAt float64 `json:"available_at"`
}

// Usable waits until YouTube accepts the link. A prefetched link is usually ready.
// The advertised time is conservative, so a one-byte probe checks earlier.
func (s Stream) Usable(ctx context.Context) error {
	until := time.UnixMilli(int64(s.AvailableAt * 1000))
	if s.AvailableAt <= 0 || !time.Now().Before(until) {
		return nil
	}
	if latest := time.Now().Add(15 * time.Second); until.After(latest) {
		until = latest
	}
	for time.Now().Before(until) {
		if s.accepts(ctx) {
			return nil
		}
		select {
		case <-time.After(min(400*time.Millisecond, time.Until(until))):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}

func (s Stream) accepts(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		return false
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", "bytes=0-0")
	res, err := mediaClient.Do(req)
	if err != nil {
		return false
	}
	io.Copy(io.Discard, io.LimitReader(res.Body, 64))
	res.Body.Close()
	return res.StatusCode == http.StatusPartialContent || res.StatusCode == http.StatusOK
}

type resolveJob struct {
	done    chan struct{}
	stream  Stream
	err     error
	started time.Time
}

// Links stay valid for hours; reuse them well within that.
const resolveTTL = 90 * time.Minute

var resolves = struct {
	sync.Mutex
	jobs map[string]*resolveJob
}{jobs: map[string]*resolveJob{}}

// prefetch starts finding the audio link for id in the background, so the
// song can start as soon as it's chosen.
func prefetch(id string) *resolveJob {
	if !VideoID.MatchString(id) {
		job := &resolveJob{done: make(chan struct{}), err: errors.New("invalid video")}
		close(job.done)
		return job
	}
	resolves.Lock()
	defer resolves.Unlock()
	now := time.Now()
	for key, job := range resolves.jobs {
		if now.Sub(job.started) > resolveTTL {
			delete(resolves.jobs, key)
		}
	}
	if job := resolves.jobs[id]; job != nil {
		return job
	}
	job := &resolveJob{done: make(chan struct{}), started: now}
	resolves.jobs[id] = job
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		job.stream, job.err = resolveNow(ctx, id)
		if job.err != nil {
			resolves.Lock()
			if resolves.jobs[id] == job {
				delete(resolves.jobs, id)
			}
			resolves.Unlock()
		}
		close(job.done)
	}()
	return job
}

func Resolve(ctx context.Context, id string) (Stream, error) {
	job := prefetch(id)
	select {
	case <-job.done:
		return job.stream, job.err
	case <-ctx.Done():
		return Stream{}, ctx.Err()
	}
}

// Forget drops a link that failed to play, so the next try asks again.
func Forget(id string) {
	resolves.Lock()
	delete(resolves.jobs, id)
	resolves.Unlock()
}

const streamFormat = "ba[ext=m4a][protocol=https]/ba[protocol=https]"

func resolveNow(ctx context.Context, id string) (Stream, error) {
	var s Stream
	err := worker.call(ctx, map[string]any{"op": "resolve", "video": id}, &s)
	if errors.Is(err, ErrNoWorker) {
		var info struct {
			Stream
			HTTPHeaders map[string]string `json:"http_headers"`
		}
		var out []byte
		if out, err = Command(ctx, "--no-playlist", "-f", streamFormat, "-j", "--", "https://music.youtube.com/watch?v="+id).Output(); err == nil {
			err = json.Unmarshal(out, &info)
		}
		s = info.Stream
		if s.Headers == nil {
			s.Headers = info.HTTPHeaders
		}
	}
	if err == nil && !strings.HasPrefix(s.URL, "https://") {
		err = errors.New("no playable audio")
	}
	return s, err
}

// Reused connections to YouTube's media servers for samples and previews.
var mediaClient = &http.Client{Timeout: 40 * time.Second}

// FetchHead reads up to limit bytes from the start of a stream into w.
func FetchHead(ctx context.Context, s Stream, limit int64, w io.Writer) error {
	if err := s.Usable(ctx); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, "GET", s.URL, nil)
	if err != nil {
		return err
	}
	for k, v := range s.Headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", limit-1))
	res, err := mediaClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK && res.StatusCode != http.StatusPartialContent {
		return fmt.Errorf("media server: %s", res.Status)
	}
	_, err = io.Copy(w, io.LimitReader(res.Body, limit))
	return err
}

// Call sends one request to the worker and decodes its result into out.
func Call(ctx context.Context, request map[string]any, out any) error {
	return worker.call(ctx, request, out)
}

// Warm starts the worker early so the first song doesn't pay for it.
func Warm() { worker.warm() }

// Prefetch starts finding id's audio link in the background.
func Prefetch(id string) { prefetch(id) }

// VideoID matches a YouTube video ID.
var VideoID = regexp.MustCompile("^[a-zA-Z0-9_-]{11}$")

// Command runs yt-dlp with Elsewhere's flags, for when the worker isn't available.
func Command(ctx context.Context, args ...string) *exec.Cmd {
	flags := []string{"--ignore-config", "--no-progress", "--socket-timeout", "12", "--retries", "1", "--extractor-retries", "1"}
	if _, err := exec.LookPath("node"); err == nil {
		flags = append(flags, "--js-runtimes", "node")
	}
	return exec.CommandContext(ctx, "yt-dlp", append(flags, args...)...)
}
