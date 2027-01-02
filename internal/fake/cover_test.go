package fake

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/tag"
)

// writeCover writes a w×h PNG of one colour at path and gives its bytes.
func writeCover(t *testing.T, path string, w, h int, c color.Color) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// coverSink keeps, for each title the watch names, the bytes of the first
// cover it names with it, read when it is named: the watch lets a cover's
// file go once the next title comes.
type coverSink struct {
	played
	covers map[string][]byte
	err    error
}

func (s *coverSink) Event(ctx context.Context, e meta.Event) error {
	if e.Kind == meta.TrackChanged && !e.Track.Empty() && e.Track.ArtURL != "" && s.covers[e.Track.Title] == nil {
		data, _, err := tag.FetchCover(ctx, nil, e.Track.ArtURL)
		if err != nil && s.err == nil {
			s.err = err
		}
		s.covers[e.Track.Title] = data
	}
	return s.played.Event(ctx, e)
}

// coversNamed plays the timeline at path through its media session, as the
// in-recorder player does, and gives the cover the Windows watch named each
// title with.
func coversNamed(t *testing.T, path string) map[string][]byte {
	t.Helper()
	tl, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	got := &coverSink{covers: map[string][]byte{}}
	sink := newSessionSink(got, tl)
	if err := p.Run(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	if err := sink.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got.err != nil {
		t.Fatal(got.err)
	}
	return got.covers
}

// The in-recorder player's media session shows each item's cover, as the
// player's session does: the watch names each track with it.
func TestTheMediaSessionShowsEachItemsCover(t *testing.T) {
	dir := t.TempDir()
	red := writeCover(t, filepath.Join(dir, "red.png"), 300, 300, color.RGBA{0xc0, 0, 0, 0xff})
	blue := writeCover(t, filepath.Join(dir, "blue.png"), 300, 300, color.RGBA{0, 0, 0xc0, 0xff})
	timeline := `{"name": "covers", "seed": 1, "tail_ms": 500, "media_session": {},
  "items": [
    {"artist": "Artist", "title": "Red", "length_ms": 2000, "art": "red.png"},
    {"artist": "Artist", "title": "Blue", "length_ms": 2000, "art": "blue.png"}
  ]}`
	path := filepath.Join(dir, "covers.json")
	if err := os.WriteFile(path, []byte(timeline), 0o644); err != nil {
		t.Fatal(err)
	}
	covers := coversNamed(t, path)
	if !bytes.Equal(covers["Red"], red) || !bytes.Equal(covers["Blue"], blue) {
		t.Errorf("the watch named Red with %d bytes and Blue with %d, want each item's own cover (%d, %d)",
			len(covers["Red"]), len(covers["Blue"]), len(red), len(blue))
	}
}

// A replayed capture shows the covers the capture kept, each with the read
// that showed it: a title gets the cover the player gave it then, not the
// item's.
func TestAReplayShowsTheCapturesCovers(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 1, 19, 52, 0, 0, time.Local)
	first := writeCover(t, filepath.Join(dir, "covers", "a.png"), 300, 300, color.RGBA{0x20, 0x80, 0x20, 0xff})
	second := writeCover(t, filepath.Join(dir, "covers", "b.png"), 300, 300, color.RGBA{0x80, 0x20, 0x80, 0xff})
	writeCover(t, filepath.Join(dir, "item.png"), 300, 300, color.RGBA{0xff, 0xff, 0, 0xff})
	read := func(atMs int64, title string, lengthMs int64) meta.SessionLine {
		u := t0.Add(ms(atMs))
		return meta.SessionLine{At: t0.Add(ms(atMs)), Kind: meta.LineRead, Status: "playing", Title: title, Artist: "Artist",
			PositionMs: 0, Updated: &u, LengthMs: lengthMs, HasCover: true}
	}
	cover := func(atMs int64, title, file string) meta.SessionLine {
		return meta.SessionLine{At: t0.Add(ms(atMs)), Kind: meta.LineCover, Title: title, Width: 300, Height: 300, File: file}
	}
	writeCapture(t, filepath.Join(dir, "capture.jsonl"), []meta.SessionLine{
		read(20, "Song", 2000), cover(22, "Song", "covers/a.png"),
		read(2010, "Next", 2000), cover(2012, "Next", "covers/b.png"),
	})
	timeline := `{"name": "captured", "seed": 1, "tail_ms": 500,
  "media_session": {"capture": "capture.jsonl"},
  "items": [
    {"artist": "Artist", "title": "x", "length_ms": 2000, "art": "item.png"},
    {"artist": "Artist", "title": "y", "length_ms": 2000, "art": "item.png"}
  ]}`
	path := filepath.Join(dir, "captured.json")
	if err := os.WriteFile(path, []byte(timeline), 0o644); err != nil {
		t.Fatal(err)
	}
	covers := coversNamed(t, path)
	if !bytes.Equal(covers["Song"], first) || !bytes.Equal(covers["Next"], second) {
		t.Errorf("the watch named Song with %d bytes and Next with %d, want the capture's covers (%d, %d)",
			len(covers["Song"]), len(covers["Next"]), len(first), len(second))
	}
}

// A capture that names a cover it does not have is refused: its timeline
// would show none where the player showed one.
func TestAReplayWithoutItsCoverIsRefused(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 1, 18, 0, 57, 0, time.Local)
	u := t0
	writeCapture(t, filepath.Join(dir, "capture.jsonl"), []meta.SessionLine{
		{At: t0, Kind: meta.LineRead, Status: "playing", Title: "Song", Updated: &u, LengthMs: 2000, HasCover: true},
		{At: t0.Add(2 * time.Millisecond), Kind: meta.LineCover, Title: "Song", Width: 300, Height: 300, File: "covers/gone.png"},
	})
	timeline := `{"name": "captured", "seed": 1, "media_session": {"capture": "capture.jsonl"},
  "items": [{"artist": "Artist", "title": "x", "length_ms": 2000}]}`
	path := filepath.Join(dir, "captured.json")
	if err := os.WriteFile(path, []byte(timeline), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil || !strings.Contains(err.Error(), "gone.png") {
		t.Errorf("a capture without its cover loads: %v", err)
	}
}
