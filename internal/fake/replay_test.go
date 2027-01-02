package fake

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

// heard keeps each event with how much audio was handed on before it.
type heard struct {
	played
	at []int64
}

func (h *heard) Event(ctx context.Context, e meta.Event) error {
	if h.format.FrameBytes() > 0 {
		h.at = append(h.at, h.format.MsFromFrames(int64(len(h.frames)/h.format.FrameBytes())))
	} else {
		h.at = append(h.at, 0)
	}
	return h.played.Event(ctx, e)
}

// writeCapture writes lines as debug.media_session_capture does.
func writeCapture(t *testing.T, path string, lines []meta.SessionLine) {
	t.Helper()
	var b strings.Builder
	for _, l := range lines {
		j, err := json.Marshal(l)
		if err != nil {
			t.Fatal(err)
		}
		b.Write(append(j, '\n'))
	}
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
}

// capturedAdRenamed is a player that names an ad on time, renames it 250 ms
// later to the next track's title with the ad's length and position, and
// tells the track itself when it starts: the reads of #1132.
func capturedAdRenamed(t0 time.Time) []meta.SessionLine {
	read := func(atMs int64, title string, posMs, updatedMs, lengthMs int64) meta.SessionLine {
		u := t0.Add(ms(updatedMs))
		return meta.SessionLine{At: t0.Add(ms(atMs)), Kind: meta.LineRead, Status: "playing", Title: title, Artist: "Artist",
			PositionMs: posMs, Updated: &u, LengthMs: lengthMs}
	}
	return []meta.SessionLine{
		read(20, "Song", 0, 0, 3000),
		read(3010, "Advertisement", 0, 3000, 2000),
		{At: t0.Add(3100 * time.Millisecond), Kind: meta.LineCover, Title: "Advertisement", Width: 300, Height: 300},
		read(3260, "Next Song", 250, 3250, 2000),
		read(5010, "Next Song", 0, 5000, 3000),
	}
}

// A timeline whose media session block names a capture gives its reads, as
// they were, at the same times of the audio: the watch names what the real
// player said when it said it, whatever the items' own titles, and dates
// its timeline as the player did, moved with the audio.
func TestATimelinePlaysItsCapturedMediaSession(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 1, 16, 52, 0, 0, time.Local)
	writeCapture(t, filepath.Join(dir, "capture.jsonl"), capturedAdRenamed(t0))
	timeline := `{"name": "captured", "seed": 1, "tail_ms": 500,
  "media_session": {"capture": "capture.jsonl"},
  "items": [
    {"id": "song", "artist": "Artist", "title": "x", "length_ms": 3000},
    {"id": "ad", "kind": "ad", "title": "y", "length_ms": 2000},
    {"id": "next", "artist": "Artist", "title": "z", "length_ms": 3000}
  ]}`
	path := filepath.Join(dir, "captured.json")
	if err := os.WriteFile(path, []byte(timeline), 0o644); err != nil {
		t.Fatal(err)
	}
	tl, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	got := &heard{}
	sink := newSessionSink(got, tl)
	if err := p.Run(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	if err := sink.flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	type naming struct {
		title    string
		lengthMs int64
	}
	var named []naming
	var adAt int64 = -1
	for i, e := range got.events {
		if e.Kind != meta.TrackChanged || e.Track.Empty() {
			continue
		}
		if len(named) == 0 || named[len(named)-1].title != e.Track.Title || named[len(named)-1].lengthMs != e.Track.LengthMs {
			named = append(named, naming{e.Track.Title, e.Track.LengthMs})
		}
		if e.Track.Title == "Advertisement" && adAt < 0 {
			adAt = got.at[i]
		}
	}
	if len(named) < 3 || named[0] != (naming{"Song", 3000}) || named[1] != (naming{"Advertisement", 2000}) || named[2] != (naming{"Next Song", 0}) {
		t.Errorf("the watch named %+v, want Song, the ad, then Next Song with no length: the ad, 2 s long, is at its end", named)
	}
	for _, n := range named {
		if n.title == "x" || n.title == "y" || n.title == "z" {
			t.Errorf("the watch named the item %q, not what the capture says", n.title)
		}
	}
	// The audio starts at the capture's first read, 20 ms in: the ad, read
	// 3010 ms in, is 2990 ms into the audio, where the watch reads it, as
	// the capture's poller did, and not at 3000 ms on a 250 ms grid of its
	// own.
	if adAt < 2990 || adAt >= 3000 {
		t.Errorf("the ad is named %d ms into the audio, want at 2990, when the capture read it", adAt)
	}
}

// A read gives the capture's last read by then, dated as the player dated
// it, moved as the audio is: the audio starts at the capture's first read,
// 20 ms in, or capture_from_ms after it.
func TestAReplayMovesTheCapturedDatesWithTheAudio(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 1, 16, 52, 0, 0, time.Local)
	path := filepath.Join(dir, "capture.jsonl")
	writeCapture(t, path, capturedAdRenamed(t0))
	r, err := loadReplay(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.at(sessionEpoch); got == nil || got.Title != "Song" || !got.Updated.Equal(sessionEpoch.Add(-20*time.Millisecond)) {
		t.Errorf("at the start: %+v", got)
	}
	got := r.at(sessionEpoch.Add(3100 * time.Millisecond))
	if got == nil || got.Title != "Advertisement" || got.Length != 2*time.Second || !got.Updated.Equal(sessionEpoch.Add(2980*time.Millisecond)) {
		t.Errorf("at 3100 ms: %+v", got)
	}

	if r, err = loadReplay(path, 3000); err != nil {
		t.Fatal(err)
	}
	got = r.at(sessionEpoch)
	if got == nil || got.Title != "Advertisement" || !got.Updated.Equal(sessionEpoch.Add(-20*time.Millisecond)) {
		t.Errorf("from 3000 ms, at the start: %+v", got)
	}
	if got = r.at(sessionEpoch.Add(300 * time.Millisecond)); got == nil || got.Title != "Next Song" || got.Position != 250*time.Millisecond {
		t.Errorf("from 3000 ms, at 300 ms: %+v", got)
	}

	empty := filepath.Join(dir, "empty.jsonl")
	writeCapture(t, empty, []meta.SessionLine{{At: t0, Kind: meta.LineCover}})
	if _, err := loadReplay(empty, 0); err == nil || !strings.Contains(err.Error(), "no read") {
		t.Errorf("a capture with no read: %v", err)
	}
}

// A replay reads when the capture's poller did: at each of its lines, and
// between two of them at even steps, as the poller read on while nothing
// changed; after its last line, every so often.
func TestAReplayReadsWhenTheCaptureDid(t *testing.T) {
	dir := t.TempDir()
	t0 := time.Date(2027, 1, 1, 16, 52, 0, 0, time.Local)
	path := filepath.Join(dir, "capture.jsonl")
	writeCapture(t, path, capturedAdRenamed(t0))
	r, err := loadReplay(path, 0)
	if err != nil {
		t.Fatal(err)
	}
	// The lines are 20, 3010, 3260 and 5010 ms in; the audio starts at the
	// first: 2990 ms between the first two is 12 steps of 249.17 ms.
	var got []time.Duration
	for at := sessionEpoch; at.Sub(sessionEpoch) < 5500*time.Millisecond; {
		at = r.next(at, readEvery)
		got = append(got, at.Sub(sessionEpoch))
	}
	step := 2990 * time.Millisecond / 12
	for i, want := range []time.Duration{step, 2 * step} {
		if got[i] != want {
			t.Errorf("read %d at %v, want %v", i+1, got[i], want)
		}
	}
	for _, line := range []time.Duration{2990, 3240, 4990} {
		hit := false
		for _, g := range got {
			hit = hit || g == line*time.Millisecond
		}
		if !hit {
			t.Errorf("no read at the capture's line %d ms into the audio: %v", line, got)
		}
	}
	if n := len(got); got[n-1]-got[n-2] != readEvery {
		t.Errorf("after the last line, reads %v apart, want %v", got[n-1]-got[n-2], readEvery)
	}
}
