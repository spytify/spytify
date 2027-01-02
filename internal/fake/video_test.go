package fake

import (
	"bytes"
	"context"
	"fmt"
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

// A video's track and the video, as the player's video mode named one on
// 2027-01-01, the names made up: the track, with its album and its
// length, then the video, with a single's name for its album, a frame of
// it for its cover, and a length of its own.
var (
	videoTrack = meta.TrackInfo{ID: "v", Title: "Song", Artists: []string{"A"}, Album: "Album", LengthMs: 60000, ArtURL: "file:///album.png"}
	theVideo   = meta.TrackInfo{ID: "v", Title: "Song (feat. B)", Artists: []string{"A"}, Album: "Song (feat. B)", LengthMs: 70000, ArtURL: "file:///frame.png"}
)

// videoReporter is a player in its video mode that plays item v as its
// video, its track named firstMs first, as a video's start was read on
// 2027-01-01 (20:09:15): named with the track's length, the video 95 ms
// later, started 1.2 s after its item, and its length again 270 ms after
// a seek forward.
func videoReporter(firstMs int64) *Reporter {
	r := NewReporter(Behavior{Video: true, VideoStartMs: 1200, VideoSeekMs: 250}, t0)
	r.videos = map[string]videoOf{"v": {track: videoTrack, firstMs: firstMs}}
	return r
}

// The player named the track of 2 of its 7 videos first, in place, then the
// video; it dated the position at 0:00 with the track's length until the
// video started, then at 0:00 again with the video's. After a seek forward
// it told the track's length again for a moment; not after the seek back,
// nor after a restart, from which the position ran at once.
func TestThePlayerTellsAVideosTrackThenTheVideoThenItsStart(t *testing.T) {
	play(t, videoReporter(250), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(theVideo)), []SessionReport{display(videoTrack), timeline(0, 60000)}},
		{250, nil, []SessionReport{display(theVideo)}},
		{1199, nil, nil},
		{1200, nil, []SessionReport{timeline(0, 70000)}},
		{20000, hear(meta.Event{Kind: meta.Seeked, Track: theVideo, PositionMs: 40000}), []SessionReport{timeline(40000, 60000)}},
		{20250, nil, []SessionReport{timeline(40250, 70000)}},
		{30000, hear(meta.Event{Kind: meta.Seeked, Track: theVideo, PositionMs: 10000}), []SessionReport{timeline(10000, 70000)}},
		{40000, hear(meta.Event{Kind: meta.TrackChanged, Track: theVideo, PositionMs: 0, Restart: true}), []SessionReport{timeline(0, 70000)}},
		{41000, hear(statusChanged(meta.Paused)), []SessionReport{timeline(1000, 70000), status(meta.Paused)}},
	})
}

// The other 5 videos were named at once, and started the same way.
func TestThePlayerTellsAVideoAtOnceThenItsStart(t *testing.T) {
	play(t, videoReporter(0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(theVideo)), []SessionReport{display(theVideo), timeline(0, 60000)}},
		{1200, nil, []SessionReport{timeline(0, 70000)}},
		{2200, hear(statusChanged(meta.Paused)), []SessionReport{timeline(1000, 70000), status(meta.Paused)}},
	})
}

// An item skipped to before its video starts is told with its own length,
// and its position runs.
func TestTheItemAfterAVideoHasItsOwnLength(t *testing.T) {
	play(t, videoReporter(0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(theVideo)), []SessionReport{display(theVideo), timeline(0, 60000)}},
		{600, hear(trackChanged(other)), []SessionReport{display(other), timeline(0, 30000)}},
		{1200, nil, []SessionReport{timeline(600, 30000)}},
	})
}

// writeFrame writes at path a 300×300 PNG of a 16:9 frame letterboxed in
// it, as the player gave for a video's cover (#1131).
func writeFrame(t *testing.T, path string) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for y := range 300 {
		for x := range 300 {
			c := color.RGBA{0, 0, 0, 0xff}
			if y >= 66 && y < 234 {
				c = color.RGBA{0x60, 0x90, 0xc0, 0xff}
			}
			img.Set(x, y, c)
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// videoTimeline writes a timeline of a track, then a track with a video, in
// the player's video mode or not, the second dragged forward 2 s in when
// seek, and gives its path and the covers: the tracks' album cover, and
// the video's frame.
func videoTimeline(t *testing.T, video, seek bool) (path string, album, frame []byte) {
	t.Helper()
	dir := t.TempDir()
	album = writeCover(t, filepath.Join(dir, "album.png"), 300, 300, color.RGBA{0xc0, 0x40, 0, 0xff})
	frame = writeFrame(t, filepath.Join(dir, "frame.png"))
	mode, drag := `"video": true, `, `, "seek_at_ms": 2000, "seek_to_ms": 4000`
	if !video {
		mode = ""
	}
	if !seek {
		drag = ""
	}
	timeline := `{"name": "video", "seed": 1, "tail_ms": 500,
  "media_session": {` + mode + `"video_start_ms": 1000, "video_seek_ms": 250},
  "items": [
    {"artist": "A", "title": "First", "album": "Album", "length_ms": 3000, "art": "album.png"},
    {"artist": "A", "title": "Song", "album": "Album", "length_ms": 4000, "art": "album.png",
     "video": {"title": "Song (feat. B)", "album": "Song (feat. B)", "art": "frame.png", "length_ms": 7000, "intro_ms": 1000, "track_first_ms": 250}` + drag + `}
  ]}`
	path = filepath.Join(dir, "video.json")
	if err := os.WriteFile(path, []byte(timeline), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, album, frame
}

// named is what the watch named: each change of title, album, length or
// cover, as the recorder hears them, and when in the audio.
type named struct {
	title, album string
	lengthMs     int64
	cover        []byte
	atMs         int64
}

// watchSink keeps what the Windows watch names, each cover read when it is
// named: the watch lets a cover's file go once the next title comes.
type watchSink struct {
	played
	names []named
	err   error
}

func (s *watchSink) Event(ctx context.Context, e meta.Event) error {
	if e.Kind == meta.TrackChanged && !e.Track.Empty() {
		n := named{title: e.Track.Title, album: e.Track.Album, lengthMs: e.Track.LengthMs}
		if s.format.FrameBytes() > 0 {
			n.atMs = s.format.MsFromFrames(int64(len(s.frames) / s.format.FrameBytes()))
		}
		if len(s.names) > 0 {
			if last := s.names[len(s.names)-1]; last.title == n.title && e.Track.ArtURL != "" {
				n.cover = last.cover
			}
		}
		if n.cover == nil && e.Track.ArtURL != "" {
			data, _, err := tag.FetchCover(ctx, nil, e.Track.ArtURL)
			if err != nil && s.err == nil {
				s.err = err
			}
			n.cover = data
		}
		if len(s.names) == 0 || !sameNamed(s.names[len(s.names)-1], n) {
			s.names = append(s.names, n)
		}
	}
	return s.played.Event(ctx, e)
}

func sameNamed(a, b named) bool {
	return a.title == b.title && a.album == b.album && a.lengthMs == b.lengthMs && bytes.Equal(a.cover, b.cover)
}

// watchVideo plays the timeline at path through its media session, as the
// in-recorder player does, and gives what the Windows watch named, and
// the audio the player played.
func watchVideo(t *testing.T, path string) *watchSink {
	t.Helper()
	tl, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	got := &watchSink{}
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
	return got
}

// In its video mode, the player names a track's video in its place, as
// the Windows watch read the real one: the track first, with its album
// cover, then the video and its frame, with the track's length until the
// video starts, then the video's length, and the track's again for a
// moment after a seek forward. The video under the track's length is the
// track renamed in place, which the watch does not name (#1132): it names
// the video with its own length. The same timeline out of the video mode
// names the track alone.
func TestTheWatchReadsAVideoAsThePlayersVideoModeTellsIt(t *testing.T) {
	path, album, frame := videoTimeline(t, true, true)
	got := watchVideo(t, path)
	want := []named{
		{title: "First", album: "Album", lengthMs: 3000, cover: album},
		{title: "Song", album: "Album", lengthMs: 4000, cover: album},
		{title: "Song (feat. B)", album: "Song (feat. B)", lengthMs: 7000, cover: frame},
		{title: "Song (feat. B)", album: "Song (feat. B)", lengthMs: 4000, cover: frame},
		{title: "Song (feat. B)", album: "Song (feat. B)", lengthMs: 7000, cover: frame},
	}
	if !namesAre(got.names, want) {
		t.Errorf("the watch named\n%s\nwant\n%s", describeNames(got.names), describeNames(want))
	}

	path, album, _ = videoTimeline(t, false, true)
	got = watchVideo(t, path)
	want = []named{
		{title: "First", album: "Album", lengthMs: 3000, cover: album},
		{title: "Song", album: "Album", lengthMs: 4000, cover: album},
	}
	if !namesAre(got.names, want) {
		t.Errorf("out of the video mode, the watch named\n%s\nwant\n%s", describeNames(got.names), describeNames(want))
	}
}

func namesAre(got, want []named) bool {
	if len(got) != len(want) {
		return false
	}
	for i := range want {
		if !sameNamed(got[i], want[i]) {
			return false
		}
	}
	return true
}

func describeNames(ns []named) string {
	var b strings.Builder
	for _, n := range ns {
		fmt.Fprintf(&b, "  %s / %s, %d ms, a cover of %d bytes, at %d ms\n", n.title, n.album, n.lengthMs, len(n.cover), n.atMs)
	}
	return b.String()
}

// idled is a sink told of the time that passes with no audio.
type idled struct {
	played
	idleMs int64
}

func (s *idled) Idle(_ context.Context, d time.Duration) error {
	s.idleMs += d.Milliseconds()
	return nil
}

// In its video mode, the player plays a video's sound in place of its
// track's: none until the video starts, the player having no audio session
// (the recorder logged it at each video's start, and its return as the
// video started), then the video's own sound, the track, and its own sound
// to the video's end, as the file of a track played whole in the video
// mode was the video's length, 321 s for a track of 260 s.
func TestAVideoPlaysItsOwnSoundAroundTheTrack(t *testing.T) {
	for _, video := range []bool{true, false} {
		path, _, _ := videoTimeline(t, video, false)
		tl, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		p, err := NewPlayer(tl, false)
		if err != nil {
			t.Fatal(err)
		}
		got := &idled{}
		if err := p.Run(context.Background(), got); err != nil {
			t.Fatal(err)
		}
		if want := map[bool]int64{true: 1000, false: 0}[video]; got.idleMs != want {
			t.Errorf("video mode %v: the player had no sound for %d ms, want %d", video, got.idleMs, want)
		}
		f, track, err := tl.ItemAudio(1)
		if err != nil {
			t.Fatal(err)
		}
		fb := int64(f.FrameBytes())
		length, from := int64(3000+4000+500), int64(3000)
		if video {
			length, from = 3000+7000+500, 3000+1000
		}
		if n := f.MsFromFrames(int64(len(got.frames)) / fb); n != length {
			t.Errorf("video mode %v: the player played %d ms, want %d", video, n, length)
		}
		at := f.FramesFromMs(from) * fb
		if at+int64(len(track)) > int64(len(got.frames)) || !bytes.Equal(got.frames[at:at+int64(len(track))], track) {
			t.Errorf("video mode %v: the track does not play from %d ms", video, from)
		}
		if video && silent(got.frames[f.FramesFromMs(3000)*fb:at]) {
			t.Error("the video's own sound before the track is silent")
		}
	}
}

func silent(b []byte) bool {
	for _, x := range b {
		if x != 0 {
			return false
		}
	}
	return true
}

// A video's times are checked: its length holds its intro and the track.
func TestAVideoShorterThanItsTrackIsRefused(t *testing.T) {
	dir := t.TempDir()
	timeline := `{"name": "short", "seed": 1, "media_session": {"video": true},
  "items": [{"title": "Song", "length_ms": 4000, "video": {"length_ms": 4500, "intro_ms": 1000}}]}`
	path := filepath.Join(dir, "short.json")
	if err := os.WriteFile(path, []byte(timeline), 0o644); err != nil {
		t.Fatal(err)
	}
	tl, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := NewPlayer(tl, false); err == nil || !strings.Contains(err.Error(), "video") {
		t.Errorf("a video shorter than its intro and track plays: %v", err)
	}
}
