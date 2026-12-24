package fakeplayer

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

// Each test plays a timeline with the fake player to an output and records
// it with the capture helper and spytifyd --once, as on a desktop. Each
// says what the recorder does today: a fix that changes a case changes the
// test with it.
//
// They run only with SPYTIFY_FAKE_E2E=1, SPYTIFY_FAKE_DEVICE naming an
// output nobody hears ("CABLE Input") and SPYTIFY_TAP the capture helper.
// Each plays for 20 to 35 s, about 4 minutes in all. The recorder's
// settings, socket and files are in a folder of its own. More variables:
//
//   - SPYTIFY_FAKE_E2E_KEEP=<dir> keeps each run in <dir>, in a folder
//     named after the test and SPYTIFY_FAKE_E2E_LABEL;
//   - SPYTIFY_FAKE_E2E_REPLAY=1, with SPYTIFY_FAKE_E2E_KEEP, checks the
//     runs kept there again instead of playing them;
//   - SPYTIFY_FAKE_E2E_SPYTIFYD=<exe> records with another recorder, such
//     as a release's, and only reports what it made.

// A player with no audio session for its first 13 s, as the player of #802
// at Record. Today Song A's take begins at its notice, with no sound, and
// Song B's cut is looked for up to Song A's first sound and its length: so
// Song A's file holds Song A's last 2 s and all of Song B, and Song B is
// not kept. The same with 2.0.2. A fix changes this case.
func TestAPlayerWithNoStreamFor13s(t *testing.T) {
	r := setup(t).record(t, `{"no_stream_until_ms": 13000}`, "", songs(14000, 4000))
	r.logSaid(t, "has no active audio session", "only zeros", "only silence from the capture for 10s while the player plays",
		"the output device of process", "plays to its output", "sound from the capture again")
	r.silencesWere(t, "raised: only silence from the capture for 10s while the player plays", "withdrawn")
	a := r.one(t, "Song A")
	if a.DurationMs < 5800 || a.DurationMs > 6100 || a.Partial || a.Muted {
		t.Errorf("Song A: %d ms, partial %v, muted %v; want about 6000 ms, its last 2 s and Song B, unmarked", a.DurationMs, a.Partial, a.Muted)
	}
	if holes := r.holes(t, a); len(holes) != 0 {
		t.Errorf("Song A's silences %v; want none: its silent head is not saved", holes)
	}
	if len(r.finished["Song B"]) != 0 || len(r.skips["Song B"]) != 1 {
		t.Errorf("Song B saved %d times, skipped %v; want one skip", len(r.finished["Song B"]), r.skips["Song B"])
	}
}

// The output goes away 3 s into Song A and comes back 1.5 s later.
func TestADropoutIsSavedWithItsSilence(t *testing.T) {
	r := setup(t).record(t, `{"lost_at_ms": 4000, "then": "move", "gap_ms": 1500}`, "", songs(8000, 8500))
	a := r.saved(t, "Song A")
	if a.DurationMs < 7950 || a.DurationMs > 8050 {
		t.Errorf("Song A: %d ms; want 8000", a.DurationMs)
	}
	// The sound stops earlier by what the stream held unplayed, up to the
	// fake player's 300 ms lead and its buffer, and comes back on the
	// player's clock.
	if holes := r.holes(t, a); len(holes) != 1 || holes[0].from < 2450 || holes[0].from > 2950 || holes[0].to < 4420 || holes[0].to > 4600 {
		t.Errorf("Song A's silences %v; want one, from 50 to 550 ms before 3000 ms in, to 4500", holes)
	}
	b := r.saved(t, "Song B")
	if b.DurationMs < 8450 || b.DurationMs > 8560 {
		t.Errorf("Song B: %d ms; want 8500", b.DurationMs)
	}
	if holes := r.holes(t, b); len(holes) != 0 {
		t.Errorf("Song B's silences %v; want none", holes)
	}
	r.helperSaid(t, "has no active audio session", "plays to its output")
	if r.silent {
		t.Error("capture_silent for a dropout of 1.5 s")
	}
}

// cutShort checks a track of 8 s whose output went away 3 s in. Today the
// recorder trims its silent end and saves the rest, unmarked, as the whole
// track: its zeros never last 5 s with 10 s of the track left, which marks
// a track muted. 2.0.2 does the same.
func cutShort(t *testing.T, r *run) {
	t.Helper()
	a := r.saved(t, "Song A")
	if a.DurationMs < 2450 || a.DurationMs > 2950 {
		t.Errorf("Song A: %d ms; want what played before the output went, 3000 ms but what the stream held", a.DurationMs)
	}
	if reason := r.skipped(t, "Song B"); reason != proto.SkipSilent {
		t.Errorf("Song B skipped as %q; want %q", reason, proto.SkipSilent)
	}
}

func TestALostOutputCutsTheTrackShort(t *testing.T) {
	r := setup(t).record(t, `{"lost_at_ms": 4000, "then": "stop"}`, "", songs(8000, 8500))
	cutShort(t, r)
	r.helperSaid(t, "has no active audio session", "only zeros")
}

func TestAStreamOfZerosCutsTheTrackShortToo(t *testing.T) {
	r := setup(t).record(t, `{"lost_at_ms": 4000, "then": "silence"}`, "", songs(8000, 8500))
	cutShort(t, r)
	r.helperSaid(t, "only zeros")
	if strings.Contains(r.afterSound(), "has no active audio session") {
		t.Error("the stream of zeros is an inactive session")
	}
}

// 5 s without output in the middle of a track of 30 s: saved whole with its
// silence, and marked muted. 2.0.2 marks nothing.
func TestADropoutInATrackOf30sIsMarkedMuted(t *testing.T) {
	r := setup(t).record(t, `{"lost_at_ms": 13000, "then": "move", "gap_ms": 5000}`, "", songs(30000))
	a := r.one(t, "Song A")
	if a.DurationMs < 29900 || a.DurationMs > 30100 || !a.Muted || a.Partial {
		t.Errorf("Song A: %d ms, muted %v, partial %v; want 30000 ms, marked muted", a.DurationMs, a.Muted, a.Partial)
	}
	if holes := r.holes(t, a); len(holes) != 1 || holes[0].from < 11400 || holes[0].from > 11950 || holes[0].to < 16900 || holes[0].to > 17100 {
		t.Errorf("Song A's silences %v; want one, from 12 s in but what the stream held, to 17 s", holes)
	}
	r.helperSaid(t, "has no active audio session", "only zeros", "only zeros from the capture in the middle of a track while the player plays", "plays to its output", "sound from the capture again")
	r.silencesWere(t, "raised: only zeros from the capture in the middle of a track while the player plays", "withdrawn")
}

// A track of 30 s whose output goes away for good 10 s in. Today it is
// marked muted, not partial, and saved as what played: its silent end is
// trimmed. 2.0.2 saves the same, unmarked.
func TestATrackOf30sLostForGoodIsMarkedMuted(t *testing.T) {
	r := setup(t).record(t, `{"lost_at_ms": 11000, "then": "stop"}`, "", songs(30000))
	a := r.one(t, "Song A")
	if a.DurationMs < 9400 || a.DurationMs > 9950 || !a.Muted || a.Partial {
		t.Errorf("Song A: %d ms, muted %v, partial %v; want 10 s but what the stream held, marked muted", a.DurationMs, a.Muted, a.Partial)
	}
	if holes := r.holes(t, a); len(holes) != 0 {
		t.Errorf("Song A's silences %v; want none", holes)
	}
	r.helperSaid(t, "has no active audio session", "only zeros", "only zeros from the capture in the middle of a track while the player plays")
	r.silencesWere(t, "raised: only zeros from the capture in the middle of a track while the player plays")
}

// A next asked through the recorder 6 s into Song A comes back through the
// player's media session, and one the user presses in the player 6 s into
// Song B skips it too.
func TestActionsThroughTheRecorderAndInThePlayerSkipTheirTracks(t *testing.T) {
	r := setup(t).record(t, "", `"actions": [{"at_ms": 6000, "cmd": "next"}], "player_actions": [{"at_ms": 12000, "cmd": "next"}]`, songs(12000, 11000, 9000))
	// The fake player says it sent the command once the recorder answered,
	// after the media session handed it the command back.
	r.fakeSaid(t, "next from the media session", "next in the player at 12000 ms")
	r.fakeSaid(t, "timeline: player.control next at 6000 ms, sent through the recorder")
	for _, title := range []string{"Song A", "Song B"} {
		if reason := r.skipped(t, title); reason != proto.SkipIncomplete {
			t.Errorf("%s skipped as %q; want %q", title, reason, proto.SkipIncomplete)
		}
	}
	if c := r.saved(t, "Song C"); c.DurationMs < 8900 || c.DurationMs > 9100 {
		t.Errorf("Song C: %d ms; want 9000", c.DurationMs)
	}
}

// A track of 4 s, first reported 1.5 s in, after one of 28 s that lost its
// output for 6 s. Main before #1041 took it for a repeat there: it dropped
// the take as partial and saved the rest, 2.5 s, as the track.
func TestATrackOf4sAfterOneOf28sIsSavedWhole(t *testing.T) {
	r := setup(t).record(t, `{"lost_at_ms": 12000, "then": "move", "gap_ms": 6000}`, "", songs(28000, 4000))
	if strings.Contains(r.log, "started over") {
		t.Errorf("the recorder took a track for one started over\n%s", r.log)
	}
	if b := r.saved(t, "Song B"); b.DurationMs < 3900 || b.DurationMs > 4100 {
		t.Errorf("Song B: %d ms; want 4000", b.DurationMs)
	}
}

// songs are the items Song A, Song B and on, of these lengths, each after
// 500 ms of silence but the first.
func songs(lengths ...int64) string {
	var items []string
	for i, ms := range lengths {
		gap := int64(500)
		if i == 0 {
			gap = 0
		}
		items = append(items, fmt.Sprintf(`{"artist": "Fake Artist", "title": "Song %c", "album": "Fake Album", "track_number": %d, "length_ms": %d, "gap_ms": %d}`, 'A'+i, i+1, ms, gap))
	}
	return strings.Join(items, ",\n    ")
}

// rig is what a run needs: the programs, the output and the capture helper.
type rig struct {
	bin, device, tap string
	// recorder is the recorder's executable: this tree's, or another.
	recorder string
	// keep is where runs are kept, empty for none; replay checks them
	// again instead of playing.
	keep   string
	replay bool
}

var (
	build    sync.Once
	bin      string
	buildErr error
)

func TestMain(m *testing.M) {
	code := m.Run()
	if bin != "" {
		os.RemoveAll(bin)
	}
	os.Exit(code)
}

// setup skips the test unless SPYTIFY_FAKE_E2E is set, and builds the fake
// player and the recorder once.
func setup(t *testing.T) *rig {
	t.Helper()
	if os.Getenv("SPYTIFY_FAKE_E2E") == "" {
		t.Skip("plays to an output through the capture helper and a recorder: SPYTIFY_FAKE_E2E=1, with SPYTIFY_FAKE_DEVICE and SPYTIFY_TAP")
	}
	g := &rig{device: os.Getenv("SPYTIFY_FAKE_DEVICE"), tap: os.Getenv("SPYTIFY_TAP"), keep: os.Getenv("SPYTIFY_FAKE_E2E_KEEP")}
	g.replay = g.keep != "" && os.Getenv("SPYTIFY_FAKE_E2E_REPLAY") != ""
	if g.replay {
		return g
	}
	if g.device == "" || g.tap == "" {
		t.Fatal("SPYTIFY_FAKE_E2E needs SPYTIFY_FAKE_DEVICE, an output nobody hears, and SPYTIFY_TAP, the capture helper")
	}
	build.Do(func() {
		if bin, buildErr = os.MkdirTemp("", "spy-fake"); buildErr != nil {
			return
		}
		for _, cmd := range []string{"fakeplayer", "spytifyd"} {
			b := exec.Command("go", "build", "-o", filepath.Join(bin, cmd+".exe"), "../../cmd/"+cmd)
			b.Env = append(os.Environ(), "CGO_ENABLED=0")
			if out, err := b.CombinedOutput(); err != nil {
				buildErr = fmt.Errorf("go build %s: %v\n%s", cmd, err, out)
				return
			}
		}
	})
	if buildErr != nil {
		t.Fatal(buildErr)
	}
	g.bin, g.recorder = bin, filepath.Join(bin, "spytifyd.exe")
	if exe := os.Getenv("SPYTIFY_FAKE_E2E_SPYTIFYD"); exe != "" {
		g.recorder = exe
	}
	return g
}

// run is what the recorder made of one run.
type run struct {
	dir      string
	log      string
	played   string // the fake player's output
	order    []string
	titles   map[string]string // take id: title
	finished map[string][]proto.TrackFinishedEvent
	skips    map[string][]proto.SkipReason
	silent   bool
	silences []string // capture_silent raised or withdrawn, in order
}

// record plays items, 1 s of silence first, with output as the timeline's
// audio_output block and fields as more of its fields, each empty for none.
// With fields, the recorder also answers on a socket, and the fake player
// sends the timeline's actions through it. Another recorder's run is only
// reported, and the test skipped.
func (g *rig) record(t *testing.T, output, fields, items string) *run {
	t.Helper()
	dir := t.TempDir()
	if g.keep != "" {
		dir = filepath.Join(g.keep, t.Name()+"-"+os.Getenv("SPYTIFY_FAKE_E2E_LABEL"))
		if !g.replay {
			if err := os.RemoveAll(dir); err != nil {
				t.Fatal(err)
			}
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	if !g.replay {
		g.play(t, dir, output, fields, items)
	}
	logged, _ := os.ReadFile(filepath.Join(dir, "spytifyd.log"))
	played, _ := os.ReadFile(filepath.Join(dir, "fakeplayer.log"))
	r := &run{dir: dir, log: string(logged), played: string(played), titles: map[string]string{},
		finished: map[string][]proto.TrackFinishedEvent{}, skips: map[string][]proto.SkipReason{}}
	f, err := os.Open(filepath.Join(dir, "events.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var ev proto.Event
		if err := json.Unmarshal(lines.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		r.take(ev)
	}
	t.Logf("recorded in %s", dir)
	r.report(t)
	if !g.replay && g.recorder != filepath.Join(g.bin, "spytifyd.exe") {
		t.Skip("another recorder: only reported")
	}
	return r
}

// play runs the recorder and the fake player in dir.
func (g *rig) play(t *testing.T, dir, output, fields, items string) {
	t.Helper()
	var more string
	if output != "" {
		more += fmt.Sprintf("\n  \"audio_output\": %s,", output)
	}
	if fields != "" {
		more += "\n  " + fields + ","
	}
	timeline := filepath.Join(dir, "timeline.json")
	body := fmt.Sprintf(`{
  "name": "e2e", "rate": 48000, "seed": 11, "tail_ms": 500,%s
  "items": [
    %s
  ]
}`, more, items)
	if err := os.WriteFile(timeline, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "CI", "SPYTIFY_REAL_OPEN", "SPYTIFY_SENTRY_DSN", "APPDATA", "LOCALAPPDATA", "SPYTIFY_CONFIG", "SPYTIFY_SOCKET", "SPYTIFY_TARGET_PROCESS", "SPYTIFY_TAP":
			continue
		}
		env = append(env, kv)
	}
	// A socket path within Windows' 108 bytes.
	short, err := os.MkdirTemp("", "spy")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(short)
	socket := filepath.Join(short, "s.sock")
	env = append(env,
		"APPDATA="+filepath.Join(dir, "roaming"), "LOCALAPPDATA="+filepath.Join(dir, "local"),
		"SPYTIFY_CONFIG="+filepath.Join(dir, "config.toml"), "SPYTIFY_SOCKET="+socket,
		"SPYTIFY_TARGET_PROCESS=fakeplayer", "SPYTIFY_TAP="+g.tap)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	recArgs := []string{"--once", "--events", filepath.Join(dir, "events.jsonl"), "--wait-target", "20s",
		"--set", "output.dir=" + filepath.Join(dir, "out"), "--set", "encode.format=wav"}
	fakeArgs := []string{"--device", g.device, "--start-delay", "1s", "--lead-in", "1s"}
	if fields != "" {
		recArgs = append(recArgs, "--serve")
		fakeArgs = append(fakeArgs, "--recorder", socket)
	}
	rec := exec.CommandContext(ctx, g.recorder, recArgs...)
	fake := exec.CommandContext(ctx, filepath.Join(g.bin, "fakeplayer.exe"), append(fakeArgs, timeline)...)
	for name, c := range map[string]*exec.Cmd{"spytifyd": rec, "fakeplayer": fake} {
		out, err := os.Create(filepath.Join(dir, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, out, out
	}
	if err := rec.Start(); err != nil {
		t.Fatal(err)
	}
	ferr := fake.Run()
	rerr := rec.Wait()
	if ferr != nil || rerr != nil {
		logged, _ := os.ReadFile(filepath.Join(dir, "spytifyd.log"))
		played, _ := os.ReadFile(filepath.Join(dir, "fakeplayer.log"))
		t.Fatalf("fakeplayer: %v; spytifyd: %v\n%s\n%s", ferr, rerr, played, logged)
	}
}

// take notes what ev says of the takes.
func (r *run) take(ev proto.Event) {
	switch ev.Method {
	case proto.EventTrackStarted:
		var p proto.TrackStartedEvent
		_ = ev.Decode(&p)
		r.titles[p.ID] = p.Title
		if !slices.Contains(r.order, p.Title) {
			r.order = append(r.order, p.Title)
		}
	case proto.EventTrackFinished:
		var p proto.TrackFinishedEvent
		_ = ev.Decode(&p)
		r.finished[r.titles[p.ID]] = append(r.finished[r.titles[p.ID]], p)
	case proto.EventTrackSkipped:
		var p proto.TrackSkippedEvent
		_ = ev.Decode(&p)
		r.skips[r.titles[p.ID]] = append(r.skips[r.titles[p.ID]], p.Reason)
	case proto.EventError:
		var p proto.ErrorEvent
		_ = ev.Decode(&p)
		if p.Code == proto.ErrorCaptureSilent && p.Msg != "" {
			r.silent = true
			r.silences = append(r.silences, "raised: "+p.Msg)
		} else if p.Code == proto.ErrorCaptureSilent {
			r.silences = append(r.silences, "withdrawn")
		}
	}
}

// report logs the capture helper's lines, what the recorder made of each
// take and capture_silent.
func (r *run) report(t *testing.T) {
	t.Helper()
	for _, l := range strings.Split(r.log, "\n") {
		if strings.Contains(l, "capture") || strings.Contains(l, "spytify-tap") {
			t.Logf("  log: %s", strings.TrimSpace(l))
		}
	}
	for _, title := range r.order {
		for _, f := range r.finished[title] {
			t.Logf("%s: saved, %d ms, partial %v, muted %v, low volume %v, its silences %v", title, f.DurationMs, f.Partial, f.Muted, f.LowVolume, r.holes(t, f))
		}
		for _, s := range r.skips[title] {
			t.Logf("%s: skipped, %s", title, s)
		}
	}
	t.Logf("capture_silent: %q", r.silences)
}

// saved is the one file of title, saved whole: not partial, not marked.
func (r *run) saved(t *testing.T, title string) proto.TrackFinishedEvent {
	t.Helper()
	f := r.one(t, title)
	if f.Partial || f.Muted || f.LowVolume {
		t.Errorf("%s: saved partial %v, muted %v, low volume %v; want whole", title, f.Partial, f.Muted, f.LowVolume)
	}
	return f
}

// one is the one file of title, however it is marked.
func (r *run) one(t *testing.T, title string) proto.TrackFinishedEvent {
	t.Helper()
	if got := r.finished[title]; len(got) == 1 && len(r.skips[title]) == 0 {
		return got[0]
	}
	t.Fatalf("%s: saved %d times, skipped %v; want one file\n%s", title, len(r.finished[title]), r.skips[title], r.log)
	return proto.TrackFinishedEvent{}
}

// skipped is why title was not saved, when it was skipped once and never
// saved.
func (r *run) skipped(t *testing.T, title string) proto.SkipReason {
	t.Helper()
	if len(r.skips[title]) != 1 || len(r.finished[title]) != 0 {
		t.Fatalf("%s: skipped %v, saved %d times; want one skip\n%s", title, r.skips[title], len(r.finished[title]), r.log)
	}
	return r.skips[title][0]
}

// span is a stretch of a file, in ms.
type span struct{ from, to int64 }

// holes are the stretches of a saved file at digital silence, under
// -80 dBFS for 20 ms or more: an output that goes away leaves zeros, where
// the fade between two tracks keeps some signal.
func (r *run) holes(t *testing.T, track proto.TrackFinishedEvent) []span {
	t.Helper()
	f, data, err := pcm.ReadWAV(track.Path)
	if err != nil {
		t.Fatal(err)
	}
	win := f.FramesFromMs(5) * int64(f.FrameBytes())
	var holes []span
	from := int64(-1)
	for at := int64(0); at+win <= int64(len(data)); at += win {
		ms := at / win * 5
		if _, rms := f.Level(data[at : at+win]); rms < -80 {
			if from < 0 {
				from = ms
			}
			continue
		}
		if from >= 0 && ms-from >= 20 {
			holes = append(holes, span{from, ms})
		}
		from = -1
	}
	if end := int64(len(data)) / win * 5; from >= 0 && end-from >= 20 {
		holes = append(holes, span{from, end})
	}
	return holes
}

// afterSound is the recorder's log from the capture helper's first sound.
func (r *run) afterSound() string {
	_, after, _ := strings.Cut(r.log, "capture: sound from process")
	return after
}

// helperSaid checks that the capture helper said each of lines, in that
// order, after its first sound.
func (r *run) helperSaid(t *testing.T, lines ...string) {
	t.Helper()
	inOrder(t, "the capture helper, after its first sound,", r.afterSound(), r.log, lines)
}

// logSaid checks that the recorder's log says each of lines, in that
// order, from its start.
func (r *run) logSaid(t *testing.T, lines ...string) {
	t.Helper()
	inOrder(t, "the recorder's log", r.log, r.log, lines)
}

// fakeSaid checks that the fake player said each of lines, in that order.
func (r *run) fakeSaid(t *testing.T, lines ...string) {
	t.Helper()
	inOrder(t, "the fake player", r.played, r.played, lines)
}

func inOrder(t *testing.T, who, text, all string, lines []string) {
	t.Helper()
	for _, l := range lines {
		_, after, ok := strings.Cut(text, l)
		if !ok {
			t.Errorf("%s did not say %q, in this order: %q\n%s", who, l, lines, all)
			return
		}
		text = after
	}
}

// silencesWere checks capture_silent raised and withdrawn, in that order.
func (r *run) silencesWere(t *testing.T, want ...string) {
	t.Helper()
	if !slices.Equal(r.silences, want) {
		t.Errorf("capture_silent: %q; want %q", r.silences, want)
	}
}
