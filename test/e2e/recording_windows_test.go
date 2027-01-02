//go:build windows

package e2e

import (
	"bufio"
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"maps"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

var update = flag.Bool("update", false, "rewrite testdata/windows-recording.golden")

// What a user who records on Windows gets, from spytifyd and spytify-cli
// as they ship, with the settings a user keeps (MP3, covers, a folder per
// artist and album) and a playlist per session. The fake player plays
// testdata/timelines/windows-recording.json in real time, so that the
// commands land where a user would send them:
//
//   - Session 1: characters and a folder name Windows refuses, accents,
//     two artists, a short track, a pause, a track restarted from the
//     player 2 s into its 5 s, which is saved partial by itself as it
//     played all but its last 5 s, an ad, a track moved along its track bar
//     and saved with Keep anyway, then the last track played again from
//     its start, as repeat one does.
//   - Session 2 starts as session 1 ends, from two Starts sent at once. It
//     saves a second copy of the first track (recorder.duplicates=suffix)
//     and is stopped while the player is paused in the third.
//   - Session 3 ends at the first track already recorded
//     (recorder.stop_at_recorded).
//   - Keep anyway saves the take session 2 was stopped in, into session
//     2's playlist, and shutdown waits for it to be saved.
//
// It compares the files saved (names, lengths, tags, covers), each
// session's playlist and what became of each take with
// testdata/windows-recording.golden. go test ./test/e2e -run
// TestWhatARecordingOnWindowsSaves -update rewrites it.
func TestWhatARecordingOnWindowsSaves(t *testing.T) {
	testkit.Need(t, "ffprobe", exec.LookPath)
	e := newEnv(t)
	events := filepath.Join(e.dir, "events.jsonl")
	d, logs := e.startDaemon(t, "--fake", filepath.Join("..", "..", "testdata", "timelines", "windows-recording.json"),
		"--fake-realtime", "--events", events, "--set", "output.dir="+e.out, "--set", "output.playlist=true")
	w := &watch{t: t, path: events, logs: logs}
	began := time.Now()

	// Session 1.
	e.mustCLI("start")
	top := w.next("start of From the Top", 60*time.Second, started("From the Top"))
	time.Sleep(time.Until(top.at.Add(2 * time.Second)))
	e.mustCLI("control", "restart")
	seeked := w.next("seeked take", 60*time.Second, skipped(proto.SkipSeeked))
	w.from(seeked, "offer to keep", 10*time.Second, keepable(seeked.id, true))
	e.mustCLI("keep", seeked.id)
	last := w.next("start of What? Now: Live", 30*time.Second, started("What? Now: Live"))
	// Into the 2 s gap after its 3 s: the player starts it over once it
	// has played.
	time.Sleep(time.Until(last.at.Add(3900 * time.Millisecond)))
	e.mustCLI("control", "restart")
	w.next("end of the session", 30*time.Second, ended)

	// Session 2, from two Starts at once.
	e.mustCLI("set", "recorder.duplicates=suffix")
	var wg sync.WaitGroup
	starts := make([]string, 2)
	for i := range starts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			out, err := e.cli("start")
			if err != nil {
				out = "refused: " + out
			}
			starts[i] = strings.TrimSpace(out)
		}()
	}
	wg.Wait()
	// Stopped while the player is paused, the take is what played before
	// the pause, however long the command takes.
	held := w.next("start of Hold That Thought", 30*time.Second, started("Hold That Thought"))
	w.next("pause", 30*time.Second, paused)
	e.mustCLI("stop", "--now")
	w.next("end of the session", 30*time.Second, ended)
	w.from(held, "offer to keep", 10*time.Second, keepable(held.id, true))

	// Session 3 ends at a track already recorded.
	e.mustCLI("set", "recorder.duplicates=skip", "recorder.stop_at_recorded=true")
	e.mustCLI("start")
	w.next("end of the session", 30*time.Second, ended)

	// The take session 2 was stopped in is kept after session 3, and is
	// still being saved as shutdown comes.
	e.mustCLI("keep", held.id)
	e.mustCLI("shutdown")
	if err := d.wait(30 * time.Second); err != nil {
		t.Fatalf("spytifyd: %v\n%s", err, lastLines(logs.String(), 100))
	}
	t.Logf("played and saved in %s", time.Since(began).Round(100*time.Millisecond))

	got := describe(t, e.out, w.read(), starts)
	golden := filepath.Join("testdata", "windows-recording.golden")
	if *update {
		if err := os.MkdirAll("testdata", 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(golden)
	if err != nil {
		t.Fatal(err)
	}
	if diff := compareGolden(string(want), got); diff != "" {
		t.Fatalf("%s\ngot:\n%s\nlog:\n%s", diff, got, lastLines(logs.String(), 100))
	}
}

// daemon is a running spytifyd.
type daemon struct {
	cmd  *exec.Cmd
	done chan error
}

func (e *env) startDaemon(t *testing.T, args ...string) (*daemon, *syncBuffer) {
	t.Helper()
	logs := &syncBuffer{}
	cmd := exec.Command(exe("spytifyd"), args...)
	cmd.Env, cmd.Stdout, cmd.Stderr = e.vars, logs, logs
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	d := &daemon{cmd: cmd, done: make(chan error, 1)}
	go func() { d.done <- cmd.Wait() }()
	t.Cleanup(func() {
		select {
		case err := <-d.done:
			d.done <- err
		default:
			cmd.Process.Kill()
			<-d.done
		}
	})
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(e.socket); err == nil {
			return d, logs
		}
		if time.Now().After(deadline) {
			t.Fatalf("spytifyd did not listen; log:\n%s", logs)
		}
	}
}

// wait is spytifyd's exit, once it exits.
func (d *daemon) wait(limit time.Duration) error {
	select {
	case err := <-d.done:
		d.done <- err
		return err
	case <-time.After(limit):
		return fmt.Errorf("still running after %s", limit)
	}
}

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// event is one line of spytifyd --events, with when the test read it.
type event struct {
	proto.Event
	n  int
	id string
	at time.Time
}

// watch follows the event file spytifyd writes.
type watch struct {
	t    *testing.T
	path string
	logs *syncBuffer

	seen   map[int]time.Time
	cursor int
}

// read is every complete line of the file so far.
func (w *watch) read() []event {
	f, err := os.Open(w.path)
	if err != nil {
		return nil
	}
	defer f.Close()
	if w.seen == nil {
		w.seen = map[int]time.Time{}
	}
	var out []event
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		var ev proto.Event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			break // a line being written
		}
		n := len(out)
		if _, ok := w.seen[n]; !ok {
			w.seen[n] = time.Now()
		}
		var p struct {
			ID string `json:"id"`
		}
		ev.Decode(&p)
		out = append(out, event{Event: ev, n: n, id: p.ID, at: w.seen[n]})
	}
	return out
}

// next waits for the first event past the last one found that match
// takes, and moves past it.
func (w *watch) next(what string, limit time.Duration, match func(event) bool) event {
	w.t.Helper()
	ev := w.from(event{n: w.cursor - 1}, what, limit, match)
	w.cursor = ev.n + 1
	return ev
}

// from waits for the first event after after that match takes.
func (w *watch) from(after event, what string, limit time.Duration, match func(event) bool) event {
	w.t.Helper()
	for deadline := time.Now().Add(limit); ; time.Sleep(20 * time.Millisecond) {
		for _, ev := range w.read() {
			if ev.n > after.n && match(ev) {
				return ev
			}
		}
		if time.Now().After(deadline) {
			w.t.Fatalf("no %s within %s; log:\n%s", what, limit, lastLines(w.logs.String(), 100))
		}
	}
}

func started(title string) func(event) bool {
	return func(ev event) bool {
		var p proto.TrackStartedEvent
		return ev.Method == proto.EventTrackStarted && ev.Decode(&p) == nil && p.Title == title
	}
}

func skipped(why proto.SkipReason) func(event) bool {
	return func(ev event) bool {
		var p proto.TrackSkippedEvent
		return ev.Method == proto.EventTrackSkipped && ev.Decode(&p) == nil && p.Reason == why
	}
}

func keepable(id string, can bool) func(event) bool {
	return func(ev event) bool {
		var p proto.TrackKeepableEvent
		return ev.Method == proto.EventTrackKeepable && ev.Decode(&p) == nil && p.ID == id && p.Keepable == can
	}
}

func ended(ev event) bool {
	var p proto.SessionStateEvent
	return ev.Method == proto.EventSessionState && ev.Decode(&p) == nil && p.State == proto.StateIdle
}

func paused(ev event) bool {
	var p proto.SessionStateEvent
	return ev.Method == proto.EventSessionState && ev.Decode(&p) == nil && p.State == proto.StatePaused
}

var (
	takeID = regexp.MustCompile(`^(\d{8}-\d{6})-(\d{3})$`)
	// dated is a date in a playlist's name, with the number a second
	// playlist of the same minute gets.
	dated = regexp.MustCompile(`\d{4}-\d{2}-\d{2} \d{2}\.\d{2}( \(\d+\))?`)
	// A second Start is refused whether the first is still starting or
	// already running.
	sessionID, activeSession = regexp.MustCompile(`\d{8}-\d{6}`), regexp.MustCompile(`already (starting|running)`)
)

// session is what one session did, as its events tell.
type session struct {
	takes    map[string][]string
	ended    []string
	playlist string
}

// describe is what the sessions did and saved, take by take, with the
// dates in names written <date>. The order of events from takes saved
// while the next ones play depends on how long the encodes take: each
// take's lines are kept apart.
func describe(t *testing.T, out string, evs []event, starts []string) string {
	t.Helper()
	var b strings.Builder
	for i, s := range starts {
		starts[i] = activeSession.ReplaceAllString(sessionID.ReplaceAllString(s, "<id>"), "already starting or running")
	}
	slices.Sort(starts)
	fmt.Fprintf(&b, "two starts at once:\n")
	for _, s := range starts {
		fmt.Fprintf(&b, "  %s\n", s)
	}

	var sessions []*session
	byID := map[string]*session{}
	take := func(id string) (*session, string) {
		m := takeID.FindStringSubmatch(id)
		if m == nil || byID[m[1]] == nil {
			t.Fatalf("take %q of no session", id)
		}
		return byID[m[1]], m[2]
	}
	add := func(id, line string) {
		s, n := take(id)
		s.takes[n] = append(s.takes[n], line)
	}
	for _, ev := range evs {
		switch ev.Method {
		case proto.EventSessionState:
			var p proto.SessionStateEvent
			ev.Decode(&p)
			if p.State != proto.StateIdle || len(sessions) == 0 {
				continue
			}
			s := sessions[len(sessions)-1]
			if p.Playlist != "" {
				s.playlist = relative(t, out, p.Playlist)
				s.ended = append(s.ended, "playlist "+dated.ReplaceAllString(s.playlist, "<date>"))
			}
			if p.AtRecorded {
				s.ended = append(s.ended, "at a track already recorded")
			}
		case proto.EventTrackStarted:
			var p proto.TrackStartedEvent
			ev.Decode(&p)
			if m := takeID.FindStringSubmatch(p.ID); m != nil && byID[m[1]] == nil {
				s := &session{takes: map[string][]string{}}
				sessions = append(sessions, s)
				byID[m[1]] = s
			}
			add(p.ID, fmt.Sprintf("%s - %s", p.Artist, p.Title))
		case proto.EventTrackFinished:
			var p proto.TrackFinishedEvent
			ev.Decode(&p)
			kind := "saved"
			if p.Partial {
				kind = "kept"
			}
			add(p.ID, kind+" "+relative(t, out, p.Path))
		case proto.EventTrackSkipped:
			var p proto.TrackSkippedEvent
			ev.Decode(&p)
			line := "skipped " + string(p.Reason)
			if p.Path != "" {
				line += ", has " + relative(t, out, p.Path)
			}
			if p.Of != "" {
				_, n := take(p.Of)
				line += ", saved by " + n
			}
			add(p.ID, line)
		case proto.EventTrackKeepable:
			var p proto.TrackKeepableEvent
			ev.Decode(&p)
			if p.Keepable {
				add(p.ID, "could be kept")
			}
		}
	}
	var playlists []string
	for i, s := range sessions {
		fmt.Fprintf(&b, "session %d: %s\n", i+1, strings.Join(s.ended, ", "))
		for _, n := range slices.Sorted(maps.Keys(s.takes)) {
			fmt.Fprintf(&b, "  %s %s\n", n, strings.Join(s.takes[n], "; "))
		}
		if s.playlist != "" {
			if slices.Contains(playlists, s.playlist) {
				t.Errorf("session %d writes over the playlist %s", i+1, s.playlist)
			}
			playlists = append(playlists, s.playlist)
		}
	}

	fmt.Fprintf(&b, "files:\n")
	var files []string
	filepath.WalkDir(out, func(path string, de os.DirEntry, err error) error {
		if err == nil && !de.IsDir() {
			files = append(files, relative(t, out, path))
		}
		return nil
	})
	slices.Sort(files)
	for _, f := range files {
		fmt.Fprintf(&b, "  %s\n", dated.ReplaceAllString(f, "<date>"))
		if filepath.Ext(f) == ".mp3" {
			fmt.Fprintf(&b, "    %s\n", probe(t, filepath.Join(out, f)))
		}
	}
	for i, s := range sessions {
		if s.playlist == "" {
			continue
		}
		data, err := os.ReadFile(filepath.Join(out, s.playlist))
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "session %d's playlist:\n", i+1)
		for _, l := range strings.Split(strings.TrimRight(string(data), "\r\n"), "\n") {
			fmt.Fprintf(&b, "  %s\n", dated.ReplaceAllString(strings.TrimRight(l, "\r"), "<date>"))
		}
	}
	return b.String()
}

func relative(t *testing.T, out, path string) string {
	t.Helper()
	rel, err := filepath.Rel(out, path)
	if err != nil {
		t.Fatal(err)
	}
	return filepath.ToSlash(rel)
}

// probe is a file's length, cover and tags, as ffprobe reads them.
func probe(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "stream=codec_name,codec_type,width,height:format=duration:format_tags", "-of", "json", path).Output()
	if err != nil {
		t.Fatalf("ffprobe %s: %v", path, err)
	}
	var p struct {
		Streams []struct {
			CodecName string `json:"codec_name"`
			CodecType string `json:"codec_type"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		} `json:"streams"`
		Format struct {
			Duration string            `json:"duration"`
			Tags     map[string]string `json:"tags"`
		} `json:"format"`
	}
	if err := json.Unmarshal(out, &p); err != nil {
		t.Fatal(err)
	}
	secs, _ := strconv.ParseFloat(p.Format.Duration, 64)
	parts := []string{fmt.Sprintf("~%.1fs", secs)}
	for _, s := range p.Streams {
		if s.CodecType == "video" {
			parts = append(parts, fmt.Sprintf("cover %s %dx%d", s.CodecName, s.Width, s.Height))
		} else {
			parts = append(parts, s.CodecName)
		}
	}
	var tags []string
	for k, v := range p.Format.Tags {
		k = strings.ToLower(k)
		if k == "encoder" {
			continue
		}
		tags = append(tags, fmt.Sprintf("%s=%q", k, v))
	}
	slices.Sort(tags)
	return strings.Join(append(parts, tags...), " ")
}

// lengthOf finds a length written ~1.2s.
var lengthOf = regexp.MustCompile(`~(\d+\.\d)s`)

// compareGolden is how got differs from want, line by line; a length may
// be off by 0.3 s.
func compareGolden(want, got string) string {
	w, g := strings.Split(strings.ReplaceAll(want, "\r\n", "\n"), "\n"), strings.Split(got, "\n")
	var diffs []string
	for i := range max(len(w), len(g)) {
		var a, b string
		if i < len(w) {
			a = w[i]
		}
		if i < len(g) {
			b = g[i]
		}
		if a == b || sameButLength(a, b) {
			continue
		}
		diffs = append(diffs, fmt.Sprintf("line %d:\n  want %s\n  got  %s", i+1, a, b))
	}
	return strings.Join(diffs, "\n")
}

func sameButLength(a, b string) bool {
	la, lb := lengthOf.FindStringSubmatch(a), lengthOf.FindStringSubmatch(b)
	if la == nil || lb == nil || lengthOf.ReplaceAllString(a, "") != lengthOf.ReplaceAllString(b, "") {
		return false
	}
	x, _ := strconv.ParseFloat(la[1], 64)
	y, _ := strconv.ParseFloat(lb[1], 64)
	return math.Abs(x-y) <= 0.3
}

// lastLines is the end of a log, its last n lines.
func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	return strings.Join(lines[max(0, len(lines)-n):], "\n")
}
