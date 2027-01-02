package meta

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// A media session capture is what the player told its Windows media
// session, read after read, written to a file as JSON lines while
// debug.media_session_capture is on: one line each time a read gives
// something else than the one before, and one for each cover read. It is
// what the player really does, to prove a bug with and to copy into a
// timeline of the fake player (internal/tools/sessiontimeline); the recorder
// only writes it, and nothing sends it anywhere.

// Kinds of SessionLine.
const (
	LineRead  = "read"
	LineCover = "cover"
)

// SessionLine is one line of a capture: a read of the media session that
// differs from the one before, or the size of the cover read for a track.
type SessionLine struct {
	// At is when the read answered.
	At   time.Time `json:"at"`
	Kind string    `json:"kind"`

	// A read: what the session said, as the recorder's poller gets it.
	// Updated is when the player last dated its timeline, PositionMs where
	// it said it was then.
	Status      string     `json:"status,omitempty"`
	PositionMs  int64      `json:"position_ms"`
	Updated     *time.Time `json:"updated,omitempty"`
	LengthMs    int64      `json:"length_ms"`
	Title       string     `json:"title,omitempty"`
	Artist      string     `json:"artist,omitempty"`
	Album       string     `json:"album,omitempty"`
	AlbumArtist string     `json:"album_artist,omitempty"`
	TrackNumber int        `json:"track_number,omitempty"`
	App         string     `json:"app,omitempty"`
	HasCover    bool       `json:"has_cover,omitempty"`
	// Error is why a read gave nothing of the player ("no session", "no
	// timeline", "no playback info" or the read's own error), or why a
	// cover could not be read.
	Error string `json:"error,omitempty"`

	// A cover: the picture the session gave for Title, its size, and File,
	// its copy in the covers folder next to the capture, by the folder's
	// name and its own (media-session-covers/<hash>.jpg): a cover played
	// again is kept once.
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
	Bytes  int    `json:"bytes,omitempty"`
	File   string `json:"file,omitempty"`
}

// CoversDir is the folder, next to a capture, that holds the covers it
// read.
const CoversDir = "media-session-covers"

// Read is the line as a read of the session, as the watch judges it: nil
// for a session there was none of.
func (l SessionLine) Read() *SessionRead {
	if l.Error == captureNoSession {
		return nil
	}
	r := &SessionRead{
		Status: l.Status, Position: time.Duration(l.PositionMs) * time.Millisecond,
		Length: time.Duration(l.LengthMs) * time.Millisecond,
		Title:  l.Title, Artist: l.Artist, Album: l.Album, AlbumArtist: l.AlbumArtist, TrackNumber: l.TrackNumber,
		NoTimeline:     l.Error == captureNoTimeline,
		NoPlaybackInfo: l.Error == captureNoPlaybackInfo,
	}
	if r.Status == "" {
		r.Status = "stopped"
	}
	if l.Updated != nil {
		r.Updated = *l.Updated
	}
	return r
}

const (
	captureNoSession      = "no session"
	captureNoTimeline     = "no timeline"
	captureNoPlaybackInfo = "no playback info"
)

// maxCapture is the size at which a capture starts over, its lines until
// then kept in a file of the same name ending in .1.jsonl: a line comes
// every 4.5 s while the player plays, about 0.2 MB an hour, so this is days
// of listening.
var maxCapture int64 = 16 << 20

// ReadLine is the capture's line for a read of the session: s and err as
// the API gave them, at at.
func readLine(at time.Time, s *smtcSession, err error) SessionLine {
	l := SessionLine{At: at, Kind: LineRead}
	switch {
	case errors.Is(err, errNoTimeline):
		l.Error = captureNoTimeline
	case errors.Is(err, errNoPlaybackInfo):
		l.Error = captureNoPlaybackInfo
	case err != nil:
		l.Error = err.Error()
	case s == nil:
		l.Error = captureNoSession
	}
	if s == nil {
		return l
	}
	l.Status, l.App = s.Status, s.App
	l.PositionMs, l.LengthMs = s.Position.Milliseconds(), s.Length.Milliseconds()
	if !s.Updated.IsZero() {
		u := s.Updated
		l.Updated = &u
	}
	l.Title, l.Artist, l.Album, l.AlbumArtist, l.TrackNumber = s.Title, s.Artist, s.Album, s.AlbumArtist, s.TrackNumber
	l.HasCover = s.Thumbnail != nil
	return l
}

// sessionCapture writes a capture to the file path names, nothing while it
// names none: the setting is read at each read, so turning it on or off
// takes effect at once.
type sessionCapture struct {
	path func() string
	logf func(format string, args ...any)
	now  func() time.Time

	mu sync.Mutex
	// last is the last read's line without its time: a read that says the
	// same writes nothing.
	last string
	// failed is the last write error logged, so that a folder that cannot
	// be written logs once, not four times a second.
	failed string
}

func (c *sessionCapture) on() string {
	if c.path == nil {
		return ""
	}
	return c.path()
}

// read writes the line of a read, if it says something new.
func (c *sessionCapture) read(path string, l SessionLine) {
	c.mu.Lock()
	defer c.mu.Unlock()
	key := l
	key.At = time.Time{}
	b, _ := json.Marshal(key)
	if string(b) == c.last {
		return
	}
	c.last = string(b)
	c.write(path, l)
}

// cover writes the cover data, as the poller read it for title: its line,
// and the picture itself in the covers folder, once.
func (c *sessionCapture) cover(path, title string, data []byte, err error) {
	l := SessionLine{At: c.now(), Kind: LineCover, Title: title, Bytes: len(data)}
	if err != nil {
		l.Error = err.Error()
	} else if cfg, format, derr := image.DecodeConfig(bytes.NewReader(data)); derr != nil {
		l.Error = "unreadable picture: " + derr.Error()
	} else {
		l.Width, l.Height = cfg.Width, cfg.Height
		if name, err := keepCover(filepath.Dir(path), format, data); err != nil {
			l.Error = "cover not kept: " + err.Error()
		} else {
			l.File = name
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.write(path, l)
}

// keepCover writes data, a picture of format, in the covers folder of dir,
// named after its hash so that one picture is kept once; it gives its path
// from dir, with forward slashes.
func keepCover(dir, format string, data []byte) (string, error) {
	ext := ".jpg"
	if format == "png" {
		ext = ".png"
	}
	sum := sha256.Sum256(data)
	name := CoversDir + "/" + hex.EncodeToString(sum[:8]) + ext
	full := filepath.Join(dir, filepath.FromSlash(name))
	if _, err := os.Stat(full); err == nil {
		return name, nil
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", err
	}
	return name, os.WriteFile(full, data, 0o644)
}

func (c *sessionCapture) write(path string, l SessionLine) {
	b, err := json.Marshal(l)
	if err == nil {
		err = appendLine(path, append(b, '\n'))
	}
	if err == nil {
		c.failed = ""
		return
	}
	if err.Error() != c.failed && c.logf != nil {
		c.logf("media session capture: %v", err)
	}
	c.failed = err.Error()
}

// appendLine adds b to the file at path, which starts over once it holds
// maxCapture bytes, its lines kept in the .1.jsonl file.
func appendLine(path string, b []byte) error {
	if fi, err := os.Stat(path); err == nil && fi.Size()+int64(len(b)) > maxCapture {
		old := strings.TrimSuffix(path, ".jsonl") + ".1.jsonl"
		_ = os.Remove(old)
		if err := os.Rename(path, old); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// captureAPI is the media session API with each read written to a capture.
// The cover of a read is written when the poller reads it, as it reads one
// once per track.
type captureAPI struct {
	smtcAPI
	c *sessionCapture
}

func (a captureAPI) session(names []string) (*smtcSession, error) {
	s, err := a.smtcAPI.session(names)
	path := a.c.on()
	if path == "" {
		return s, err
	}
	a.c.read(path, readLine(a.c.now(), s, err))
	if s != nil && s.Thumbnail != nil {
		// A copy: the API may give the same session again.
		cp := *s
		read, title := s.Thumbnail, s.Title
		cp.Thumbnail = func() ([]byte, error) {
			data, err := read()
			if p := a.c.on(); p != "" {
				a.c.cover(p, title, data, err)
			}
			return data, err
		}
		return &cp, err
	}
	return s, err
}
