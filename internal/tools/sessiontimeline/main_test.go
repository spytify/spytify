package main

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
)

// capture writes, as debug.media_session_capture does, a player that plays
// Song from 1 s before the capture, names an ad at 3 s, renames it 250 ms
// later to the next track's title with the ad's length, then plays Next
// Song at 5 s, paused 2 s at 1.5 s into it. The ad's cover is a 300×200
// PNG in the covers folder.
func capture(t *testing.T, dir string) (string, []byte) {
	t.Helper()
	t0 := time.Date(2027, 1, 1, 16, 52, 0, 0, time.UTC)
	at := func(msec int64) time.Time { return t0.Add(time.Duration(msec) * time.Millisecond) }
	read := func(atMs int64, status, title string, posMs, updatedMs, lengthMs int64) meta.SessionLine {
		u := at(updatedMs)
		return meta.SessionLine{At: at(atMs), Kind: meta.LineRead, Status: status, Title: title, Artist: "Artist",
			PositionMs: posMs, Updated: &u, LengthMs: lengthMs}
	}
	var pic bytes.Buffer
	if err := png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 300, 200))); err != nil {
		t.Fatal(err)
	}
	cover := meta.CoversDir + "/0123456789abcdef.png"
	if err := os.MkdirAll(filepath.Join(dir, meta.CoversDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, filepath.FromSlash(cover)), pic.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	lines := []meta.SessionLine{
		read(0, "playing", "Song", 1000, 0, 4000),
		read(3010, "playing", "Advertisement", 0, 3000, 2000),
		{At: at(3100), Kind: meta.LineCover, Title: "Advertisement", Width: 300, Height: 200, Bytes: pic.Len(), File: cover},
		read(3260, "playing", "Next Song", 250, 3250, 2000),
		read(5010, "playing", "Next Song", 0, 5000, 9000),
		read(6510, "paused", "Next Song", 1500, 6500, 9000),
		read(8510, "playing", "Next Song", 1500, 8500, 9000),
		read(12010, "playing", "Next Song", 5000, 12000, 9000),
	}
	var b bytes.Buffer
	for _, l := range lines {
		j, _ := json.Marshal(l)
		b.Write(append(j, '\n'))
	}
	path := filepath.Join(dir, "media-session.jsonl")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, pic.Bytes()
}

// A capture becomes a timeline the fake player loads: one item per audio
// the player told of, the renamed ad one item, a pause where the position
// stood, the player already into the first item when the capture began,
// the real cover as the ad's art, and the capture beside it to play back.
func TestACaptureBecomesATimeline(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	path, pic := capture(t, src)
	tlPath, err := convert(path, out, options{name: "ad-renamed"})
	if err != nil {
		t.Fatal(err)
	}
	var tl timeline
	data, err := os.ReadFile(tlPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		t.Fatal(err)
	}
	if tl.Session.Capture != "ad-renamed.capture.jsonl" || tl.Start == nil || *tl.Start != (start{Item: 0, AtMs: 1000}) || tl.LeadInMs != 0 {
		t.Errorf("timeline = %+v", tl)
	}
	type want struct {
		title             string
		length            int64
		pauseAt, pauseFor int64
		art               string
	}
	var got []want
	for _, it := range tl.Items {
		got = append(got, want{it.Title, it.LengthMs, it.PauseAtMs, it.PauseMs, it.Art})
	}
	cover := meta.CoversDir + "/0123456789abcdef.png"
	exp := []want{
		{"Song", 4000, 0, 0, "none"},
		{"Advertisement", 2000, 0, 0, cover},
		{"Next Song", 5010, 1500, 2000, "none"},
	}
	if len(got) != len(exp) {
		t.Fatalf("items %+v, want %+v", got, exp)
	}
	for i := range exp {
		if got[i] != exp[i] {
			t.Errorf("item %d = %+v, want %+v", i, got[i], exp[i])
		}
	}
	if kept, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(cover))); err != nil || !bytes.Equal(kept, pic) {
		t.Errorf("the real cover is not the ad's art: %v", err)
	}
	if _, err := fake.Load(tlPath); err != nil {
		t.Errorf("the fake player does not load it: %v", err)
	}
}

// With -standin-covers, an item's art is a plain picture of the real
// cover's size and format, and the real one is not copied.
func TestAStandInCoverHasTheRealOnesSize(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	path, _ := capture(t, src)
	tlPath, err := convert(path, out, options{name: "ad-renamed", standin: true})
	if err != nil {
		t.Fatal(err)
	}
	var tl timeline
	data, _ := os.ReadFile(tlPath)
	if err := json.Unmarshal(data, &tl); err != nil {
		t.Fatal(err)
	}
	art := tl.Items[1].Art
	if art != meta.CoversDir+"/0123456789abcdef-standin.png" {
		t.Fatalf("the ad's art is %q", art)
	}
	f, err := os.Open(filepath.Join(out, filepath.FromSlash(art)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	cfg, format, err := image.DecodeConfig(f)
	if err != nil || format != "png" || cfg.Width != 300 || cfg.Height != 200 {
		t.Errorf("the stand-in is %s %dx%d, %v", format, cfg.Width, cfg.Height, err)
	}
	if _, err := os.Stat(filepath.Join(out, meta.CoversDir, "0123456789abcdef.png")); !os.IsNotExist(err) {
		t.Errorf("the real cover was copied: %v", err)
	}
}

// -from and -to keep the capture's span: the last read before -from, which
// says what plays when the timeline starts, and none after -to. The audio
// starts at -from, into the item that plays then.
func TestACaptureSpanBecomesATimeline(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	path, _ := capture(t, src)
	t0 := time.Date(2027, 1, 1, 16, 52, 0, 0, time.UTC)
	tlPath, err := convert(path, out, options{name: "span", from: t0.Add(3100 * time.Millisecond), to: t0.Add(6000 * time.Millisecond)})
	if err != nil {
		t.Fatal(err)
	}
	var tl timeline
	data, _ := os.ReadFile(tlPath)
	if err := json.Unmarshal(data, &tl); err != nil {
		t.Fatal(err)
	}
	// The ad, read at 3010 ms, is the first read kept: the audio starts
	// 90 ms after it, 100 ms into the ad.
	if tl.Session.CaptureFromMs != 90 || tl.Start == nil || *tl.Start != (start{Item: 0, AtMs: 100}) {
		t.Errorf("timeline = %+v, start %+v", tl.Session, tl.Start)
	}
	if len(tl.Items) != 2 || tl.Items[0].Title != "Advertisement" || tl.Items[0].LengthMs != 2000 || tl.Items[1].Title != "Next Song" {
		t.Errorf("items = %+v", tl.Items)
	}
	lines, err := readCapture(filepath.Join(out, "span.capture.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if first, last := lines[0], lines[len(lines)-1]; first.Title != "Advertisement" || last.At.After(t0.Add(6*time.Second)) {
		t.Errorf("the span kept %d lines, from %+v to %+v", len(lines), first, last)
	}
	if _, err := fake.Load(tlPath); err != nil {
		t.Errorf("the fake player does not load it: %v", err)
	}
}

// The reads of a real ad break, 2027-01-01 18:00:54 to 18:01:57, the
// player's name made up: the position runs slower than the clock at the
// track's end, an ad comes, a second ad of the same title starts at 0 with
// its own length, and the next track's length comes one read before its
// title.
func TestARealAdBreakBecomesItsItems(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	t0 := time.Date(2027, 1, 1, 18, 0, 54, 0, time.Local)
	at := func(msec int64) time.Time { return t0.Add(time.Duration(msec) * time.Millisecond) }
	read := func(atMs int64, title, artist string, posMs, updatedMs, lengthMs int64) meta.SessionLine {
		u := at(updatedMs)
		return meta.SessionLine{At: at(atMs), Kind: meta.LineRead, Status: "playing", Title: title, Artist: artist,
			PositionMs: posMs, Updated: &u, LengthMs: lengthMs, App: "Vendor.TunesMusic_0abc!Tunes"}
	}
	const ad = "Listen to Tunes, ad-free."
	lines := []meta.SessionLine{
		read(251, "Poison", "Alice Cooper", 266872, 130, 269713),
		read(2252, "Poison", "Alice Cooper", 268745, 2005, 269713),
		read(3002, "Poison", "Alice Cooper", 268761, 2916, 269713),
		read(3252, ad, "Tunes", 14, 3026, 29597),
		read(31752, ad, "Tunes", 28632, 31676, 29597),
		read(32753, ad, "Tunes", 18, 32623, 26776),
		read(58753, ad, "Tunes", 25825, 58729, 26776),
		read(59503, ad, "Tunes", 19, 59432, 536067),
		read(59753, "November Rain", "Guns N' Roses", 19, 59432, 536067),
		read(63254, "November Rain", "Guns N' Roses", 3821, 63234, 536067),
	}
	var b bytes.Buffer
	for _, l := range lines {
		j, _ := json.Marshal(l)
		b.Write(append(j, '\n'))
	}
	path := filepath.Join(src, "media-session.jsonl")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	tlPath, err := convert(path, out, options{name: "break"})
	if err != nil {
		t.Fatal(err)
	}
	var tl timeline
	data, _ := os.ReadFile(tlPath)
	if err := json.Unmarshal(data, &tl); err != nil {
		t.Fatal(err)
	}
	type want struct {
		title, artist string
		length        int64
		seekAt        int64
	}
	var got []want
	for _, it := range tl.Items {
		got = append(got, want{it.Title, it.Artist, it.LengthMs, it.SeekAtMs})
	}
	// Each item from where the player dated its start to where it dated
	// the next one's, the last up to its last read.
	exp := []want{
		{"Poison", "Alice Cooper", 269754, 0},
		{"Listen to Player, ad-free.", "Player", 29593, 0},
		{"Listen to Player, ad-free.", "Player", 26808, 0},
		{"November Rain", "Guns N' Roses", 3841, 0},
	}
	if len(got) != len(exp) {
		t.Fatalf("items %+v, want %+v", got, exp)
	}
	for i := range exp {
		if got[i] != exp[i] {
			t.Errorf("item %d = %+v, want %+v", i, got[i], exp[i])
		}
	}
	for _, f := range []string{tlPath, filepath.Join(out, "break.capture.jsonl")} {
		data, _ := os.ReadFile(f)
		if bytes.Contains(bytes.ToLower(data), []byte("tunes")) {
			t.Errorf("%s holds the player's name:\n%s", filepath.Base(f), data)
		}
	}
}

// videoCapture writes a capture of the player's video mode: Song named
// with its album cover, renamed 250 ms later in place to its video, with
// a frame of it letterboxed in a square for its cover (#1131), then the
// video's length.
func videoCapture(t *testing.T, dir string) (path string, album, frame []byte) {
	t.Helper()
	t0 := time.Date(2027, 1, 1, 20, 9, 15, 0, time.UTC)
	at := func(msec int64) time.Time { return t0.Add(time.Duration(msec) * time.Millisecond) }
	read := func(atMs int64, title, album string, lengthMs int64) meta.SessionLine {
		u := at(atMs)
		return meta.SessionLine{At: at(atMs), Kind: meta.LineRead, Status: "playing", Title: title, Artist: "Artist", Album: album,
			PositionMs: atMs, Updated: &u, LengthMs: lengthMs, HasCover: true}
	}
	pic := func(name string, band int) []byte {
		img := image.NewRGBA(image.Rect(0, 0, 300, 300))
		for y := range 300 {
			for x := range 300 {
				c := color.RGBA{0xc0, 0x40, 0, 0xff}
				if y < band || y >= 300-band {
					c = color.RGBA{0, 0, 0, 0xff}
				}
				img.Set(x, y, c)
			}
		}
		var b bytes.Buffer
		if err := png.Encode(&b, img); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(dir, meta.CoversDir), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, meta.CoversDir, name), b.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	album, frame = pic("album.png", 0), pic("frame.png", 66)
	cover := func(atMs int64, title, name string, data []byte) meta.SessionLine {
		return meta.SessionLine{At: at(atMs), Kind: meta.LineCover, Title: title, Width: 300, Height: 300, Bytes: len(data), File: meta.CoversDir + "/" + name}
	}
	lines := []meta.SessionLine{
		read(0, "Song", "Album", 60000), cover(2, "Song", "album.png", album),
		read(250, "Song (feat. B)", "Song (feat. B)", 60000), cover(252, "Song (feat. B)", "frame.png", frame),
		read(1250, "Song (feat. B)", "Song (feat. B)", 70000),
	}
	var b bytes.Buffer
	for _, l := range lines {
		j, _ := json.Marshal(l)
		b.Write(append(j, '\n'))
	}
	path = filepath.Join(dir, "media-session.jsonl")
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
	return path, album, frame
}

// coversOf gives the cover lines of the capture a timeline plays back.
func coversOf(t *testing.T, out, name string) []meta.SessionLine {
	t.Helper()
	lines, err := readCapture(filepath.Join(out, name+".capture.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	var covers []meta.SessionLine
	for _, l := range lines {
		if l.Kind == meta.LineCover {
			covers = append(covers, l)
		}
	}
	return covers
}

// Every cover the capture kept goes with the timeline, and its line names
// the copy: a video renamed in place shows its album cover, then its
// frame, and its replay shows each with its read. The item's art is the
// first.
func TestEveryCoverOfTheCaptureIsKept(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	path, album, frame := videoCapture(t, src)
	tlPath, err := convert(path, out, options{name: "video"})
	if err != nil {
		t.Fatal(err)
	}
	covers := coversOf(t, out, "video")
	if len(covers) != 2 {
		t.Fatalf("the capture kept %d covers, want 2", len(covers))
	}
	for i, want := range [][]byte{album, frame} {
		if got, err := os.ReadFile(filepath.Join(out, filepath.FromSlash(covers[i].File))); err != nil || !bytes.Equal(got, want) {
			t.Errorf("cover %d, %s, is not the capture's: %v", i, covers[i].File, err)
		}
	}
	var tl timeline
	data, _ := os.ReadFile(tlPath)
	if err := json.Unmarshal(data, &tl); err != nil {
		t.Fatal(err)
	}
	if len(tl.Items) != 1 || tl.Items[0].Art != covers[0].File {
		t.Errorf("items %+v, want Song with its album cover", tl.Items)
	}
	if _, err := fake.Load(tlPath); err != nil {
		t.Errorf("the fake player does not load it: %v", err)
	}
}

// A stand-in keeps the black bands of the real cover, whole rows or
// columns of black at its edges, as a video's frame letterboxed in a
// square has: the rest is grey.
func TestAStandInKeepsTheRealCoversBlackBands(t *testing.T) {
	src, out := t.TempDir(), t.TempDir()
	path, _, _ := videoCapture(t, src)
	if _, err := convert(path, out, options{name: "video", standin: true}); err != nil {
		t.Fatal(err)
	}
	covers := coversOf(t, out, "video")
	if len(covers) != 2 || !strings.HasSuffix(covers[1].File, "-standin.png") {
		t.Fatalf("covers %+v", covers)
	}
	f, err := os.Open(filepath.Join(out, filepath.FromSlash(covers[1].File)))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	img, err := png.Decode(f)
	if err != nil {
		t.Fatal(err)
	}
	if b := img.Bounds(); b.Dx() != 300 || b.Dy() != 300 {
		t.Fatalf("the stand-in is %v", b)
	}
	black := func(y int) bool { r, g, b, _ := img.At(150, y).RGBA(); return r == 0 && g == 0 && b == 0 }
	for _, y := range []int{0, 65, 234, 299} {
		if !black(y) {
			t.Errorf("row %d of the stand-in is not black", y)
		}
	}
	for _, y := range []int{66, 150, 233} {
		if black(y) {
			t.Errorf("row %d of the stand-in is black", y)
		}
	}
	if _, err := os.Stat(filepath.Join(out, meta.CoversDir, "frame.png")); !os.IsNotExist(err) {
		t.Errorf("the real frame was copied: %v", err)
	}
}
