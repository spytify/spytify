// Command sessiontimeline turns a capture of the real player's media
// session (debug.media_session_capture) into a timeline of the fake player
// that plays it back:
//
//	go run ./internal/tools/sessiontimeline -capture <media-session.jsonl> -out <folder> [-name captured] [-from <time>] [-to <time>] [-standin-covers]
//
// It writes <name>.json, whose media session block names <name>.capture.jsonl,
// the capture's lines from -from to -to: the in-recorder fake player gives
// those reads as they were, at the same times of the audio. The timeline's
// items are the audio those reads tell of: one item from where the player
// said an item started (its dated position) to where the next started, with
// a pause or a seek when the position says so. An item renamed in place, as
// an ad renamed to the next track's title, is still one item, under its
// first name; one that began under the title of the item before it takes
// the name that came: Windows may give a track's length before its title.
// The files hold no player name: the session's app is left out, and the
// name it ends with is "Player" wherever the player wrote it, as the artist
// of its ads. Every cover the capture kept is copied from its covers
// folder, and its line names the copy: the replay shows each read the cover
// the player gave then, and each item's art is the first cover of its
// title. With -standin-covers, each is a plain picture of the same size and
// format in its place, for a timeline to commit: a real cover is someone's
// artwork, and an ad's shows the player's own name. A stand-in keeps the
// black bands of a picture that has some, as the frame of a music video
// the player shows in its video mode. Times are RFC 3339, as
// the capture writes them. The items' kinds, and what the recorder should
// save (expect), are left to the person who writes the test.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

func main() {
	capture := flag.String("capture", "", "the capture, media-session.jsonl")
	out := flag.String("out", ".", "the folder to write the timeline to")
	name := flag.String("name", "captured", "the timeline's name, and its file's")
	from := flag.String("from", "", "the capture's time the timeline starts at (RFC 3339); its first read when empty")
	to := flag.String("to", "", "the capture's time the timeline ends at (RFC 3339); its last line when empty")
	standin := flag.Bool("standin-covers", false, "write plain covers of the real ones' size and format, for a timeline to commit")
	flag.Parse()
	if *capture == "" {
		fmt.Fprintln(os.Stderr, "sessiontimeline: -capture names the capture to convert")
		os.Exit(2)
	}
	opts := options{name: *name, standin: *standin}
	for _, t := range []struct {
		flag string
		to   *time.Time
	}{{*from, &opts.from}, {*to, &opts.to}} {
		if t.flag == "" {
			continue
		}
		v, err := time.Parse(time.RFC3339Nano, t.flag)
		if err != nil {
			fmt.Fprintf(os.Stderr, "sessiontimeline: %v\n", err)
			os.Exit(2)
		}
		*t.to = v
	}
	path, err := convert(*capture, *out, opts)
	if err != nil {
		fmt.Fprintf(os.Stderr, "sessiontimeline: %v\n", err)
		os.Exit(1)
	}
	fmt.Println(path)
}

type options struct {
	name     string
	from, to time.Time
	standin  bool
}

// timeline is what the converter writes of a fake player's timeline.
type timeline struct {
	Name     string       `json:"name"`
	Seed     int64        `json:"seed"`
	LeadInMs int64        `json:"lead_in_ms,omitempty"`
	TailMs   int64        `json:"tail_ms"`
	Start    *start       `json:"start,omitempty"`
	Session  sessionBlock `json:"media_session"`
	Items    []item       `json:"items"`
}

type start struct {
	Item int   `json:"item"`
	AtMs int64 `json:"at_ms"`
}

type sessionBlock struct {
	Capture       string `json:"capture"`
	CaptureFromMs int64  `json:"capture_from_ms,omitempty"`
}

type item struct {
	ID          string `json:"id"`
	Artist      string `json:"artist,omitempty"`
	Title       string `json:"title"`
	Album       string `json:"album,omitempty"`
	TrackNumber int    `json:"track_number,omitempty"`
	LengthMs    int64  `json:"length_ms"`
	PauseAtMs   int64  `json:"pause_at_ms,omitempty"`
	PauseMs     int64  `json:"pause_ms,omitempty"`
	SeekAtMs    int64  `json:"seek_at_ms,omitempty"`
	SeekToMs    int64  `json:"seek_to_ms,omitempty"`
	Art         string `json:"art"`

	// begin is the capture's time the item's audio began at, and paused
	// how long it stood since; end is when its audio was last heard of.
	begin  time.Time
	paused time.Duration
	end    time.Time
	// pauseFrom is when a pause began, zero while it plays.
	pauseFrom time.Time
	pausePos  int64
	// lastPos is the position its last read gave; carried says it began
	// under the title of the item before it.
	lastPos int64
	carried bool
}

// moved is how far a dated position must be from where the item should be
// to be a seek, a restart or another item: the player's own dates drift by
// less.
const moved = 700 * time.Millisecond

func convert(capturePath, out string, o options) (string, error) {
	lines, err := readCapture(capturePath)
	if err != nil {
		return "", err
	}
	maskPlayer(lines)
	var reads []meta.SessionLine
	var kept []meta.SessionLine
	// before is the last cover of each title before -from.
	before := map[string]meta.SessionLine{}
	for _, l := range lines {
		if !o.to.IsZero() && l.At.After(o.to) {
			continue
		}
		// A read before -from is kept: it is what the session says when
		// the timeline starts.
		if !o.from.IsZero() && l.At.Before(o.from) && l.Kind != meta.LineRead {
			if l.Kind == meta.LineCover {
				before[l.Title] = l
			}
			continue
		}
		kept = append(kept, l)
		if l.Kind == meta.LineRead {
			reads = append(reads, l)
		}
	}
	if len(reads) == 0 {
		return "", errors.New("the capture has no read of the media session in that span")
	}
	if !o.from.IsZero() {
		// Only the last read before -from is needed.
		i := sort.Search(len(reads), func(i int) bool { return reads[i].At.After(o.from) })
		if i > 1 {
			drop := reads[:i-1]
			reads = reads[i-1:]
			kept = without(kept, drop)
		}
		// The read the timeline starts with shows its cover: the last one
		// before, written after it as the capture writes one.
		if c, ok := before[reads[0].Title]; ok && reads[0].At.Before(o.from) && reads[0].HasCover {
			kept = slices.Insert(kept, 1, c)
		}
	}
	first := reads[0].At
	from := first
	if !o.from.IsZero() && o.from.After(first) {
		from = o.from
	}

	items := itemsOf(reads)
	if len(items) == 0 {
		return "", errors.New("no read of the capture tells of an item that plays")
	}
	tl := timeline{Name: o.name, Seed: 1, TailMs: 2000,
		Session: sessionBlock{Capture: o.name + ".capture.jsonl", CaptureFromMs: from.Sub(first).Milliseconds()}}
	if b := items[0].begin; b.Before(from) {
		tl.Start = &start{Item: 0, AtMs: from.Sub(b).Milliseconds()}
	} else {
		tl.LeadInMs = b.Sub(from).Milliseconds()
	}
	if err := os.MkdirAll(out, 0o755); err != nil {
		return "", err
	}
	if err := copyCovers(kept, filepath.Dir(capturePath), out, o.standin); err != nil {
		return "", err
	}
	for i := range items {
		it := &items[i]
		it.ID = fmt.Sprintf("item%d", i+1)
		end := it.end
		if i+1 < len(items) {
			end = items[i+1].begin
		}
		it.LengthMs = max(end.Sub(it.begin)-it.paused, time.Millisecond).Milliseconds()
		if it.SeekAtMs >= it.LengthMs {
			it.SeekAtMs, it.SeekToMs = 0, 0
		}
		it.Art = coverOf(kept, it)
	}
	tl.Items = items

	if err := writeLines(filepath.Join(out, tl.Session.Capture), kept); err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(tl, "", "  ")
	if err != nil {
		return "", err
	}
	path := filepath.Join(out, o.name+".json")
	return path, os.WriteFile(path, append(data, '\n'), 0o644)
}

// itemsOf is the audio the reads tell of.
func itemsOf(reads []meta.SessionLine) []item {
	var items []item
	var cur *item
	for _, r := range reads {
		if r.Error != "" || r.Updated == nil || r.Title == "" {
			continue
		}
		// Where the item's audio began, by what the player dated.
		began := r.Updated.Add(-time.Duration(r.PositionMs) * time.Millisecond)
		same := cur != nil && cur.Title == r.Title && cur.Artist == r.Artist
		var drift time.Duration
		// back: the position went back since the last read.
		back := false
		if cur != nil {
			drift = began.Sub(cur.begin) - cur.paused
			back = r.PositionMs < cur.lastPos
			cur.lastPos = r.PositionMs
		}
		switch {
		case cur == nil:
		case !same && abs(drift) < moved:
			// Renamed in place: the same audio under another name. One
			// that began under the last item's title had not its own yet.
			if cur.carried {
				cur.Artist, cur.Title, cur.Album, cur.TrackNumber, cur.carried = r.Artist, r.Title, r.Album, r.TrackNumber, false
			}
			cur.end = r.At
			continue
		case !same, r.PositionMs < moved.Milliseconds() && back && drift > moved && cur.pauseFrom.IsZero():
			// Another item, or the same started over.
		case r.Status == "paused":
			if cur.pauseFrom.IsZero() {
				cur.pauseFrom, cur.pausePos = r.At, r.PositionMs
			}
			cur.end = r.At
			continue
		case !cur.pauseFrom.IsZero():
			// Resumed: the audio stood as long as the date moved.
			if drift > 0 && cur.PauseMs == 0 {
				cur.PauseAtMs, cur.PauseMs = cur.pausePos, drift.Milliseconds()
			}
			cur.paused += max(drift, 0)
			cur.pauseFrom = time.Time{}
			cur.end = r.At
			continue
		case abs(drift) >= moved && (drift < 0 || back):
			// Dragged: the audio jumped from where it was to the new
			// position. A position that runs slower than the clock, as
			// the player's at a track's end, was not dragged.
			if cur.SeekToMs == 0 && cur.SeekAtMs == 0 {
				at := r.Updated.Sub(cur.begin) - cur.paused
				cur.SeekAtMs, cur.SeekToMs = at.Milliseconds(), r.PositionMs
			}
			cur.end = r.At
			continue
		default:
			cur.end = r.At
			continue
		}
		if r.Status == "paused" {
			continue
		}
		items = append(items, item{Artist: r.Artist, Title: r.Title, Album: r.Album, TrackNumber: r.TrackNumber, begin: began, end: r.At, lastPos: r.PositionMs, carried: same})
		cur = &items[len(items)-1]
	}
	return items
}

// maskPlayer takes the player's name out of lines: the session's app, an
// id that ends with it, is left out, and the name is "Player" wherever the
// player wrote it.
func maskPlayer(lines []meta.SessionLine) {
	var name *regexp.Regexp
	for _, l := range lines {
		app := strings.TrimSuffix(strings.ToLower(l.App), ".exe")
		if i := strings.LastIndexAny(app, `!\`); i+1 < len(app) && app != "" {
			name = regexp.MustCompile(`(?i)` + regexp.QuoteMeta(app[i+1:]))
			break
		}
	}
	for i := range lines {
		l := &lines[i]
		l.App = ""
		if name == nil {
			continue
		}
		for _, s := range []*string{&l.Title, &l.Artist, &l.Album, &l.AlbumArtist} {
			*s = name.ReplaceAllString(*s, "Player")
		}
	}
}

// copyCovers copies each cover of lines from captureDir to out, or its
// stand-in, and points its line at the copy.
func copyCovers(lines []meta.SessionLine, captureDir, out string, standin bool) error {
	for i, l := range lines {
		if l.Kind != meta.LineCover || l.File == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(captureDir, filepath.FromSlash(l.File)))
		if err != nil {
			return fmt.Errorf("the cover of %q: %w", l.Title, err)
		}
		name := l.File
		if standin {
			ext := filepath.Ext(l.File)
			if data, err = standinCover(data, l.Width, l.Height, ext); err != nil {
				return err
			}
			name = strings.TrimSuffix(l.File, ext) + "-standin" + ext
		}
		dst := filepath.Join(out, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, data, 0o644); err != nil {
			return err
		}
		lines[i].File = name
	}
	return nil
}

// coverOf is the art of it: the first cover the player gave for its title
// while it played, or "none".
func coverOf(lines []meta.SessionLine, it *item) string {
	for _, l := range lines {
		if l.Kind == meta.LineCover && l.File != "" && l.Title == it.Title && !l.At.Before(it.begin) {
			return l.File
		}
	}
	return "none"
}

// standinCover is a plain grey picture of w×h in the format ext names, in
// place of the cover real: black where real has a black band along an edge,
// whole rows or columns of it, grey elsewhere.
func standinCover(real []byte, w, h int, ext string) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, max(w, 1), max(h, 1)))
	draw.Draw(img, img.Bounds(), image.Black, image.Point{}, draw.Src)
	draw.Draw(img, inside(real, img.Bounds()), &image.Uniform{color.RGBA{0x80, 0x80, 0x80, 0xff}}, image.Point{}, draw.Src)
	var b bytes.Buffer
	var err error
	if ext == ".png" {
		err = png.Encode(&b, img)
	} else {
		err = jpeg.Encode(&b, img, nil)
	}
	return b.Bytes(), err
}

// inside is the part of real's picture within its black bands, in the
// bounds of the stand-in: all of them when real has none, or cannot be read.
func inside(real []byte, r image.Rectangle) image.Rectangle {
	img, _, err := image.Decode(bytes.NewReader(real))
	if err != nil {
		return r
	}
	b := img.Bounds()
	dark := func(x, y int) bool {
		cr, cg, cb, _ := img.At(x, y).RGBA()
		return cr < 0x1800 && cg < 0x1800 && cb < 0x1800
	}
	row := func(y int) bool {
		for x := b.Min.X; x < b.Max.X; x++ {
			if !dark(x, y) {
				return false
			}
		}
		return true
	}
	col := func(x int) bool {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			if !dark(x, y) {
				return false
			}
		}
		return true
	}
	in := b
	for in.Min.Y < in.Max.Y && row(in.Min.Y) {
		in.Min.Y++
	}
	for in.Max.Y > in.Min.Y && row(in.Max.Y-1) {
		in.Max.Y--
	}
	for in.Min.X < in.Max.X && col(in.Min.X) {
		in.Min.X++
	}
	for in.Max.X > in.Min.X && col(in.Max.X-1) {
		in.Max.X--
	}
	if in.Empty() {
		// A picture all black has no band: it is one.
		return r
	}
	// In the stand-in's size, which is the real one's.
	scale := func(v, from, to int) int { return v * to / max(from, 1) }
	return image.Rect(scale(in.Min.X-b.Min.X, b.Dx(), r.Dx()), scale(in.Min.Y-b.Min.Y, b.Dy(), r.Dy()),
		scale(in.Max.X-b.Min.X, b.Dx(), r.Dx()), scale(in.Max.Y-b.Min.Y, b.Dy(), r.Dy()))
}

func readCapture(path string) ([]meta.SessionLine, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var lines []meta.SessionLine
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		var l meta.SessionLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		lines = append(lines, l)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	sort.SliceStable(lines, func(i, j int) bool { return lines[i].At.Before(lines[j].At) })
	return lines, nil
}

func writeLines(path string, lines []meta.SessionLine) error {
	var b bytes.Buffer
	for _, l := range lines {
		j, err := json.Marshal(l)
		if err != nil {
			return err
		}
		b.Write(append(j, '\n'))
	}
	return os.WriteFile(path, b.Bytes(), 0o644)
}

// without is lines but for the reads in drop.
func without(lines, drop []meta.SessionLine) []meta.SessionLine {
	gone := map[time.Time]bool{}
	for _, d := range drop {
		gone[d.At] = true
	}
	var kept []meta.SessionLine
	for _, l := range lines {
		if l.Kind == meta.LineRead && gone[l.At] {
			continue
		}
		kept = append(kept, l)
	}
	return kept
}

func abs(d time.Duration) time.Duration {
	if d < 0 {
		return -d
	}
	return d
}
