package meta

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
)

// captureLines reads a capture's lines.
func captureLines(t *testing.T, path string) []SessionLine {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var lines []SessionLine
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		var l SessionLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			t.Fatalf("line %q: %v", sc.Text(), err)
		}
		lines = append(lines, l)
	}
	return lines
}

// clock gives 21:15:16.575 on the first call, and 250 ms more at each.
type clock struct{ at time.Time }

func (c *clock) now() time.Time {
	if c.at.IsZero() {
		c.at = time.Date(2026, 12, 23, 21, 15, 16, 575e6, time.Local)
	} else {
		c.at = c.at.Add(250 * time.Millisecond)
	}
	return c.at
}

func pngOf(t *testing.T, w, h int) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, w, h))); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// Each read that says something new is a line, with what the player said
// and when it dated it; a read that says the same as the one before is
// none, and a read with no session, no timeline or no playback info says
// so. Each line reads back as the read the watch judged.
func TestTheMediaSessionCaptureWritesEachChange(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media-session.jsonl")
	updated := time.Date(2026, 12, 23, 21, 15, 15, 555e6, time.Local)
	playing := &smtcSession{App: "Player.exe", Status: "playing", Position: 17303 * time.Millisecond, Updated: updated,
		Length: 123267 * time.Millisecond, Title: "Song", Artist: "Artist", Album: "Album", AlbumArtist: "Band", TrackNumber: 3}
	paused := *playing
	paused.Status = "paused"
	f := &fakeSMTC{reads: []fakeRead{
		{s: playing}, {s: playing}, {s: &paused},
		{err: errNoTimeline}, {err: errNoTimeline},
		{err: errNoPlaybackInfo},
		{err: errors.New("Element not found")},
		{},
	}}
	c := &clock{}
	api := captureAPI{smtcAPI: f, c: &sessionCapture{path: func() string { return path }, now: c.now}}
	for range 8 {
		api.session([]string{"player"})
	}
	lines := captureLines(t, path)
	if len(lines) != 6 {
		t.Fatalf("%d lines, want 6: %+v", len(lines), lines)
	}
	first := lines[0]
	if first.Kind != LineRead || !first.At.Equal(time.Date(2026, 12, 23, 21, 15, 16, 575e6, time.Local)) || first.Status != "playing" ||
		first.PositionMs != 17303 || first.Updated == nil || !first.Updated.Equal(updated) || first.LengthMs != 123267 ||
		first.Title != "Song" || first.Artist != "Artist" || first.Album != "Album" || first.AlbumArtist != "Band" ||
		first.TrackNumber != 3 || first.App != "Player.exe" || first.Error != "" {
		t.Errorf("first line = %+v", first)
	}
	if lines[1].Status != "paused" || !lines[1].At.Equal(first.At.Add(500*time.Millisecond)) {
		t.Errorf("second line = %+v, want the pause, read third", lines[1])
	}
	for i, want := range []string{"no timeline", "no playback info", "Element not found", "no session"} {
		if got := lines[2+i].Error; got != want {
			t.Errorf("line %d says %q, want %q", 2+i, got, want)
		}
	}

	r := first.Read()
	want := SessionRead{Status: "playing", Position: 17303 * time.Millisecond, Updated: updated, Length: 123267 * time.Millisecond,
		Title: "Song", Artist: "Artist", Album: "Album", AlbumArtist: "Band", TrackNumber: 3}
	if r == nil || !r.Updated.Equal(want.Updated) {
		t.Fatalf("read back = %+v", r)
	}
	r.Updated = want.Updated
	if !reflect.DeepEqual(*r, want) {
		t.Errorf("read back = %+v, want %+v", *r, want)
	}
	if r := lines[2].Read(); r == nil || !r.NoTimeline || r.NoPlaybackInfo {
		t.Errorf("no timeline reads back as %+v", r)
	}
	if r := lines[3].Read(); r == nil || !r.NoPlaybackInfo {
		t.Errorf("no playback info reads back as %+v", r)
	}
	if r := lines[5].Read(); r != nil {
		t.Errorf("no session reads back as %+v", r)
	}
}

// A cover the poller reads is a line with its size, and the picture itself
// in the covers folder next to the capture, kept once however often it is
// read. A cover that cannot be read says why.
func TestTheMediaSessionCaptureKeepsTheRealCovers(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "media-session.jsonl")
	wide := pngOf(t, 300, 200)
	reads := 0
	s := &smtcSession{Status: "playing", Title: "Song", Thumbnail: func() ([]byte, error) { reads++; return wide, nil }}
	broken := &smtcSession{Status: "playing", Title: "Other", Thumbnail: func() ([]byte, error) { return nil, errors.New("Access is denied") }}
	f := &fakeSMTC{reads: []fakeRead{{s: s}, {s: s}, {s: broken}}}
	api := captureAPI{smtcAPI: f, c: &sessionCapture{path: func() string { return path }, now: (&clock{}).now}}
	for range 2 {
		got, _ := api.session(nil)
		data, err := got.Thumbnail()
		if err != nil || !bytes.Equal(data, wide) {
			t.Fatalf("the poller reads %d bytes, %v", len(data), err)
		}
	}
	got, _ := api.session(nil)
	if _, err := got.Thumbnail(); err == nil {
		t.Fatal("the broken cover reads")
	}
	if reads != 2 || s.Thumbnail == nil {
		t.Errorf("the player's cover was read %d times, want once per read of the poller", reads)
	}

	var covers []SessionLine
	for _, l := range captureLines(t, path) {
		if l.Kind == LineCover {
			covers = append(covers, l)
		}
	}
	if len(covers) != 3 {
		t.Fatalf("%d cover lines, want 3: %+v", len(covers), covers)
	}
	c := covers[0]
	if c.Title != "Song" || c.Width != 300 || c.Height != 200 || c.Bytes != len(wide) || !strings.HasPrefix(c.File, CoversDir+"/") || !strings.HasSuffix(c.File, ".png") {
		t.Errorf("cover line = %+v", c)
	}
	kept, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(c.File)))
	if err != nil || !bytes.Equal(kept, wide) {
		t.Errorf("the kept cover: %d bytes, %v", len(kept), err)
	}
	if covers[1].File != c.File {
		t.Errorf("the same cover is kept as %q and %q", c.File, covers[1].File)
	}
	if files, _ := os.ReadDir(filepath.Join(dir, CoversDir)); len(files) != 1 {
		t.Errorf("%d covers kept, want 1", len(files))
	}
	if covers[2].Title != "Other" || covers[2].Error != "Access is denied" || covers[2].File != "" {
		t.Errorf("the broken cover's line = %+v", covers[2])
	}
}

// With the setting off, nothing is written and the player's cover is left
// as it is; turned on, the next read is written.
func TestTheMediaSessionCaptureWritesNothingWhileOff(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media-session.jsonl")
	on := ""
	s := &smtcSession{Status: "playing", Title: "Song", Thumbnail: func() ([]byte, error) { return nil, nil }}
	f := &fakeSMTC{reads: []fakeRead{{s: s}}}
	api := captureAPI{smtcAPI: f, c: &sessionCapture{path: func() string { return on }, now: (&clock{}).now}}
	if got, _ := api.session(nil); got != s {
		t.Error("off, the session is not the player's")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("off, the capture is written: %v", err)
	}
	on = path
	api.session(nil)
	if lines := captureLines(t, path); len(lines) != 1 || lines[0].Title != "Song" {
		t.Errorf("turned on: %+v", lines)
	}
}

// A capture that reaches its size starts over, its lines until then kept
// in the .1.jsonl file, which replaces the one before.
func TestTheMediaSessionCaptureStartsOverWhenFull(t *testing.T) {
	old := maxCapture
	maxCapture = 600
	t.Cleanup(func() { maxCapture = old })
	dir := t.TempDir()
	path := filepath.Join(dir, "media-session.jsonl")
	c := &sessionCapture{now: (&clock{}).now}
	for i := range 20 {
		c.read(path, SessionLine{At: c.now(), Kind: LineRead, Status: "playing", PositionMs: int64(i) * 1000})
	}
	lines, kept := captureLines(t, path), captureLines(t, filepath.Join(dir, "media-session.1.jsonl"))
	if len(lines) == 0 || len(kept) == 0 || lines[len(lines)-1].PositionMs != 19000 || kept[len(kept)-1].PositionMs+1000 != lines[0].PositionMs {
		t.Errorf("after 20 lines: kept %d, then %d from %+v", len(kept), len(lines), lines[0])
	}
	for _, p := range []string{path, filepath.Join(dir, "media-session.1.jsonl")} {
		if fi, err := os.Stat(p); err != nil {
			t.Error(err)
		} else if fi.Size() > maxCapture {
			t.Errorf("%s holds %d bytes", filepath.Base(p), fi.Size())
		}
	}
}

// A capture that cannot be written says so in the log once, not at each
// read, and again once it could be written in between.
func TestTheMediaSessionCaptureLogsAFailureOnce(t *testing.T) {
	dir := t.TempDir()
	notDir := filepath.Join(dir, "file")
	if err := os.WriteFile(notDir, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	var logged []string
	c := &sessionCapture{now: (&clock{}).now, logf: func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, format)
	}}
	bad, good := filepath.Join(notDir, "media-session.jsonl"), filepath.Join(dir, "media-session.jsonl")
	for i := range 5 {
		c.read(bad, SessionLine{Kind: LineRead, PositionMs: int64(i)})
	}
	c.read(good, SessionLine{Kind: LineRead, PositionMs: 5})
	c.read(bad, SessionLine{Kind: LineRead, PositionMs: 6})
	if len(logged) != 2 || !strings.HasPrefix(logged[0], "media session capture:") {
		t.Errorf("logged %q, want the failure twice", logged)
	}
}

// The watch writes its reads to the file Capture names, as the platform
// gives it from debug.media_session_capture.
func TestTheMediaSessionWatchWritesItsCapture(t *testing.T) {
	path := filepath.Join(t.TempDir(), "media-session.jsonl")
	useSMTC(t, &fakeSMTC{reads: []fakeRead{
		{s: &smtcSession{App: "Player.exe", Status: "playing", Title: "One", Length: time.Minute}},
		{s: &smtcSession{App: "Player.exe", Status: "playing", Title: "Two", Length: time.Minute}},
	}})
	m := NewSMTC()
	m.Interval = time.Millisecond
	m.Capture = func() string { return path }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			select {
			case <-events:
			case <-ctx.Done():
				return
			}
		}
	}()
	waitUntil(t, "the capture", func() bool {
		b, _ := os.ReadFile(path)
		return bytes.Count(b, []byte("\n")) >= 2
	})
	cancel()
	lines := captureLines(t, path)
	if lines[0].Title != "One" || lines[1].Title != "Two" || lines[1].App != "Player.exe" {
		t.Errorf("the watch wrote %+v", lines)
	}
}
