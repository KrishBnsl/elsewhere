//go:build !darwin || dhunn_audio

package audio

// Audio on Linux and Windows: Melisma's `dhunn audio` plays files and streams, measures the
// spectrum and reads tags and embedded covers, so Elsewhere needs no system audio code here.
// A crossfade plays the incoming song on a second `dhunn audio` and blends the two volumes.

import (
	"bufio"
	"elsewhere/internal/melisma"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

type audioServer struct {
	log  string
	mu   sync.Mutex
	cmd  *exec.Cmd
	in   *json.Encoder
	out  *bufio.Scanner
	err  error
	once sync.Once
}

// servers[0] also owns tags, covers and media controls; playback moves to the other one
// whenever a crossfade hands over.
var servers = [2]*audioServer{{log: "audio.log"}, {log: "audio-crossfade.log"}}

var (
	playbackMu   sync.Mutex
	playing      = servers[0]
	fade         *crossfade
	chosenOutput string
	volumeNow    float64 // what the playing server was last told, since dhunn doesn't report it
	mediaEnabled bool
)

var sound = servers[0]

// crossfade is a song fading in on one server while the current one fades out on the other.
type crossfade struct {
	from, to   *audioServer
	fromVolume float64
	toVolume   float64
	stop       chan struct{}
	done       chan struct{}
}

func current() *audioServer {
	playbackMu.Lock()
	defer playbackMu.Unlock()
	return playing
}

func other(s *audioServer) *audioServer {
	if s == servers[0] {
		return servers[1]
	}
	return servers[0]
}

type audioReply struct {
	OK          bool           `json:"ok"`
	Error       string         `json:"error"`
	Status      int            `json:"status"`
	Elapsed     float64        `json:"elapsed"`
	Duration    float64        `json:"duration"`
	Playing     bool           `json:"playing"`
	Bands       []float32      `json:"bands"`
	Title       string         `json:"title"`
	Artist      string         `json:"artist"`
	Album       string         `json:"album"`
	AlbumArtist string         `json:"album_artist"`
	Artwork     bool           `json:"artwork"`
	Data        string         `json:"data"`
	Disc        string         `json:"disc"`
	Number      string         `json:"number"`
	TrackGain   string         `json:"track_gain"`
	AlbumGain   string         `json:"album_gain"`
	Action      int            `json:"action"`
	Adopted     bool           `json:"adopted"`
	Devices     []OutputDevice `json:"devices"`
}

func (s *audioServer) start() {
	path, err := melisma.Command()
	if err != nil {
		s.err = errors.New("Elsewhere plays sound through Melisma here, and " + err.Error())
		return
	}
	cmd := exec.Command(path, "audio")
	if f := melisma.LogFile(s.log); f != nil {
		cmd.Stderr = f
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		s.err = err
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		s.err = err
		return
	}
	if err := cmd.Start(); err != nil {
		s.err = err
		return
	}
	s.cmd, s.in = cmd, json.NewEncoder(stdin)
	s.out = bufio.NewScanner(stdout)
	s.out.Buffer(make([]byte, 64*1024), 64*1024*1024)
}

// call sends one request to the audio server, starting it the first time.
func (s *audioServer) call(request map[string]any) (audioReply, error) {
	s.once.Do(s.start)
	s.mu.Lock()
	defer s.mu.Unlock()
	var reply audioReply
	if s.err != nil {
		return reply, s.err
	}
	if err := s.in.Encode(request); err != nil {
		s.err = errors.New("the audio player stopped")
		return reply, s.err
	}
	if !s.out.Scan() {
		s.err = errors.New("the audio player stopped (see audio.log in Elsewhere's cache folder)")
		return reply, s.err
	}
	if err := json.Unmarshal(s.out.Bytes(), &reply); err != nil {
		return reply, err
	}
	if !reply.OK {
		return reply, errors.New(reply.Error)
	}
	return reply, nil
}

func readNativeMetadata(path string) Tags {
	r, err := sound.call(map[string]any{"op": "metadata", "path": path})
	if err != nil {
		return Tags{}
	}
	return Tags{Title: strings.TrimSpace(r.Title), Artist: strings.TrimSpace(r.Artist), Album: strings.TrimSpace(r.Album),
		AlbumArtist: strings.TrimSpace(r.AlbumArtist), Artwork: r.Artwork, Disc: tagNumber(r.Disc), Number: tagNumber(r.Number),
		TrackGain: tagGain(r.TrackGain), AlbumGain: tagGain(r.AlbumGain)}
}

func ReadCover(path string, embedded bool) *Cover {
	if !embedded {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil
		}
		return renderCover(data)
	}
	r, err := sound.call(map[string]any{"op": "artwork", "path": path})
	if err != nil {
		return nil
	}
	data, err := base64.StdEncoding.DecodeString(r.Data)
	if err != nil {
		return nil
	}
	return renderCover(data)
}

func ReadCoverBytes(data []byte) *Cover {
	if len(data) == 0 {
		return nil
	}
	return renderCover(data)
}

func Start(path string, volume int) error {
	CancelNext()
	_, err := current().call(map[string]any{"op": "start", "path": path, "volume": rememberVolume(volume)})
	return err
}

func StartLive(address string, volume int) bool {
	CancelNext()
	_, err := current().call(map[string]any{"op": "live", "url": address, "volume": rememberVolume(volume)})
	return err == nil
}

func rememberVolume(volume int) float64 {
	playbackMu.Lock()
	defer playbackMu.Unlock()
	volumeNow = float64(volume) / 100
	return volumeNow
}

func LiveStatus() int {
	r, err := current().call(map[string]any{"op": "live_status"})
	if err != nil {
		return -1
	}
	return r.Status
}

// started reports whether the audio server has been asked for anything yet.
func (s *audioServer) started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cmd != nil || s.err != nil
}

func State() Playback {
	s := current()
	if !s.started() {
		return Playback{} // Nothing has played yet: no need to start the player.
	}
	return s.state()
}

func (s *audioServer) state() Playback {
	r, err := s.call(map[string]any{"op": "state"})
	if err != nil {
		return Playback{}
	}
	return Playback{r.Elapsed, r.Duration, r.Playing}
}

func Resume() bool {
	_, err := current().call(map[string]any{"op": "resume"})
	return err == nil
}

func Pause() {
	CancelNext()
	current().call(map[string]any{"op": "pause"})
}

func Stop() {
	CancelNext()
	for _, s := range servers {
		if s.started() {
			s.call(map[string]any{"op": "stop"})
		}
	}
}

func Seek(at float64) {
	CancelNext()
	current().call(map[string]any{"op": "seek", "to": at})
}

func SetVolume(value int) {
	CancelNext()
	current().call(map[string]any{"op": "volume", "volume": rememberVolume(value)})
}

// outputVolume is the system's own volume: only known on macOS.
func OutputVolume() int { return -1 }

func Spectrum(at float64) ([BandCount]float32, bool) {
	var levels [BandCount]float32
	r, err := current().call(map[string]any{"op": "spectrum", "bands": BandCount})
	if err != nil {
		return levels, false
	}
	copy(levels[:], r.Bands)
	return levels, true
}

func OutputDevices() ([]OutputDevice, error) {
	reply, err := sound.call(map[string]any{"op": "devices"})
	return reply.Devices, err
}
func ChooseOutput(id string) error {
	CancelNext()
	s := current()
	if _, err := s.call(map[string]any{"op": "output", "id": id}); err != nil {
		return err
	}
	playbackMu.Lock()
	chosenOutput = id
	playbackMu.Unlock()
	// The idle server follows along so a later crossfade comes out of the same device.
	if o := other(s); o.started() {
		o.call(map[string]any{"op": "output", "id": id})
	}
	return nil
}
func StartMediaControls() {
	if runtime.GOOS != "darwin" {
		_, err := sound.call(map[string]any{"op": "media_start"})
		mediaEnabled = err == nil
	}
}
func StopMediaControls() {
	if mediaEnabled {
		sound.call(map[string]any{"op": "media_stop"})
	}
}
func PollMediaControl() int {
	if !mediaEnabled {
		return 0
	}
	r, _ := sound.call(map[string]any{"op": "media_poll"})
	return r.Action
}
func UpdateMediaControls(m MediaInfo, s Playback) {
	if mediaEnabled {
		sound.call(map[string]any{"op": "media_update", "path": m.Path, "title": m.Title, "artist": m.Artist,
			"album": m.Album, "elapsed": s.Elapsed, "duration": s.Duration, "playing": s.Playing})
	}
}

const SwitchOutputRestarts = true

func PrepareNext(path string, volume int, overlap float64) bool {
	from := current()
	target := float64(volume) / 100
	if overlap > 0 {
		if ok, tried := startCrossfade(from, path, target); tried {
			return ok
		}
	}
	_, err := from.call(map[string]any{"op": "prepare_next", "path": path, "volume": target})
	return err == nil
}

// startCrossfade reports tried=false when the songs should simply follow each other instead.
func startCrossfade(from *audioServer, path string, target float64) (ok, tried bool) {
	playbackMu.Lock()
	busy, output, fromVolume := fade != nil, chosenOutput, volumeNow
	playbackMu.Unlock()
	if busy {
		return false, true
	}
	now := from.state()
	remaining := now.Duration - now.Elapsed
	if !now.Playing || remaining <= 0.025 {
		return false, true
	}
	to := other(from)
	if !to.started() && output != "" {
		to.call(map[string]any{"op": "output", "id": output})
	}
	if _, err := to.call(map[string]any{"op": "start", "path": path, "volume": 0.0}); err != nil {
		return false, false
	}
	if next := to.state(); next.Duration <= remaining {
		to.call(map[string]any{"op": "stop"})
		return false, false
	}
	f := &crossfade{from: from, to: to, fromVolume: fromVolume, toVolume: target,
		stop: make(chan struct{}), done: make(chan struct{})}
	playbackMu.Lock()
	fade = f
	playbackMu.Unlock()
	go f.run(time.Duration(remaining * float64(time.Second)))
	return true, true
}

// run blends equal-power curves so the overlap keeps a steady loudness.
func (f *crossfade) run(length time.Duration) {
	defer close(f.done)
	began := time.Now()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	for {
		progress := min(1, float64(time.Since(began))/float64(length))
		f.from.call(map[string]any{"op": "volume", "volume": f.fromVolume * math.Cos(progress*math.Pi/2)})
		f.to.call(map[string]any{"op": "volume", "volume": f.toVolume * math.Sin(progress*math.Pi/2)})
		if progress >= 1 {
			return
		}
		select {
		case <-f.stop:
			return
		case <-tick.C:
		}
	}
}

func (f *crossfade) halt() {
	close(f.stop)
	<-f.done
}

func CancelNext() {
	playbackMu.Lock()
	f := fade
	fade = nil
	playbackMu.Unlock()
	if f == nil {
		if s := current(); s.started() {
			s.call(map[string]any{"op": "cancel_next"})
		}
		return
	}
	f.halt()
	f.to.call(map[string]any{"op": "stop"})
	f.from.call(map[string]any{"op": "volume", "volume": f.fromVolume})
}

func AdoptNext() bool {
	playbackMu.Lock()
	f := fade
	fade = nil
	playbackMu.Unlock()
	if f == nil {
		r, _ := current().call(map[string]any{"op": "adopt_next"})
		return r.Adopted
	}
	f.halt()
	f.from.call(map[string]any{"op": "stop"})
	f.to.call(map[string]any{"op": "volume", "volume": f.toVolume})
	playbackMu.Lock()
	playing, volumeNow = f.to, f.toVolume
	playbackMu.Unlock()
	return true
}
