package core

import (
	"bytes"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// fakeEncoder is the fake ffmpeg a scenario runs (fakeFFmpeg).
type fakeEncoder struct {
	log, gate string
}

// open lets the runs of the gate mode end.
func (f *fakeEncoder) open(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(f.gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
}

// runs are the arguments of each run that encoded or measured a take.
func (f *fakeEncoder) runs() []string {
	b, _ := os.ReadFile(f.log)
	var out []string
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if strings.Contains(l, "-progress") {
			out = append(out, l)
		}
	}
	return out
}

// ranOn counts the runs on the take titled title.
func (f *fakeEncoder) ranOn(title string) int {
	n := 0
	for _, r := range f.runs() {
		if strings.Contains(r, "title="+title) {
			n++
		}
	}
	return n
}

// fakeScenario plays timeline through the core, encoding to MP3 with the
// fake ffmpeg in mode; a gate mode's runs move until the test opens it.
func fakeScenario(t *testing.T, timeline, mode string, extra map[string]any) (*scenario, *fakeEncoder) {
	t.Helper()
	return fakeSessions(t, []*fake.Timeline{loadTimeline(t, timeline)}, mode, extra)
}

// fakeSessions is fakeScenario with a player of its own for each session
// in turn, playing its timeline; the settings are the first one's.
func fakeSessions(t *testing.T, tls []*fake.Timeline, mode string, extra map[string]any) (*scenario, *fakeEncoder) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	ff := &fakeEncoder{log: filepath.Join(dir, "runs"), gate: filepath.Join(dir, "gate")}
	t.Setenv("SPYTIFY_FAKE_FFMPEG", mode)
	t.Setenv("SPYTIFY_FAKE_FFMPEG_LOG", ff.log)
	t.Setenv("SPYTIFY_FAKE_FFMPEG_GATE", ff.gate)
	out := filepath.Join(dir, "out")
	store := testStore(t, dir, map[string]any{"output.dir": out}, baseSettings, tls[0].Settings, map[string]any{"encode.format": "mp3"}, extra)
	turn := &playersInTurn{}
	for _, tl := range tls {
		p, err := fake.NewPlayer(tl, false)
		if err != nil {
			t.Fatal(err)
		}
		turn.players = append(turn.players, p)
	}
	player := turn.players[0]
	logs := &bytes.Buffer{}
	log, _ := NewLogger("", &syncWriter{w: logs})
	c := New(Options{
		Env:         target.Env{Target: target.Target{ProcessNames: []string{"fakeplayer"}}, FFmpeg: exe, StateDir: filepath.Join(dir, "state")},
		Store:       store,
		Log:         log,
		Backends:    turn,
		FindProcess: func(target.Target) (target.Process, bool) { return target.Process{PID: 4242, Name: "fakeplayer"}, true },
	})
	if c.ffErr != nil {
		t.Fatal(c.ffErr)
	}
	rec := &recorder{}
	c.SetBroadcaster(rec.add)
	// Before the folder goes: no fake may still hold a file in it.
	t.Cleanup(func() {
		ff.open(t)
		c.fin.wait()
	})
	return &scenario{core: c, player: player, out: out, events: rec, logs: logs}, ff
}

// awaitEvent waits for the first event ok takes, and returns its index.
func awaitEvent(t *testing.T, s *scenario, what string, ok func(proto.Event) bool) int {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		for i, ev := range s.events.all() {
			if ok(ev) {
				return i
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no %s in 30 s; log:\n%s", what, s.logs)
	return -1
}

func isState(st proto.SessionState) func(proto.Event) bool {
	return func(ev proto.Event) bool {
		var e proto.SessionStateEvent
		return ev.Method == proto.EventSessionState && ev.Decode(&e) == nil && e.State == st
	}
}

// encodingOf takes take id's track.encoding in phase, any take's for "".
func encodingOf(id string, phase proto.EncodePhase) func(proto.Event) bool {
	return func(ev proto.Event) bool {
		var e proto.TrackEncodingEvent
		return ev.Method == proto.EventTrackEncoding && ev.Decode(&e) == nil && (id == "" || e.ID == id) && e.Phase == phase
	}
}

func skippedAs(id string, why proto.SkipReason) func(proto.Event) bool {
	return func(ev proto.Event) bool {
		var e proto.TrackSkippedEvent
		return ev.Method == proto.EventTrackSkipped && ev.Decode(&e) == nil && e.ID == id && e.Reason == why
	}
}

// recordedOf is how long the take of the track.skipped at i recorded.
func recordedOf(t *testing.T, s *scenario, i int) int64 {
	t.Helper()
	var e proto.TrackSkippedEvent
	if err := s.events.all()[i].Decode(&e); err != nil {
		t.Fatal(err)
	}
	return e.RecordedMs
}

// filesOf are the files under dir whose names hold title, temp WAVs
// included.
func filesOf(t *testing.T, dir, title string) []string {
	t.Helper()
	var out []string
	filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && (strings.Contains(d.Name(), title) || strings.HasSuffix(d.Name(), ".wav")) {
			out = append(out, p)
		}
		return nil
	})
	return out
}

// The session ends with its capture: Stop now no longer waits for ffmpeg,
// which a long take keeps busy for minutes (SPYTIFY-G), and the takes go on
// to their files after it.
func TestTheSessionEndsWhileItsTakesAreEncoded(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "gate", nil)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	idle := awaitEvent(t, s, "idle session", isState(proto.StateIdle))
	for _, ev := range s.events.all()[:idle] {
		if ev.Method == proto.EventTrackFinished {
			t.Fatalf("a take was saved before the session ended, though ffmpeg was held")
		}
	}
	if st := s.core.Status().State; st != proto.StateIdle {
		t.Fatalf("session.status says %s", st)
	}
	ff.open(t)
	s.core.Wait()
	if saved, skipped := outcome(t, s); len(saved) != 3 || len(skipped) != 0 {
		t.Fatalf("saved %v skipped %v\n%s", saved, skipped, s.logs)
	}
}

// Stop on a take under way stops its ffmpeg: no file is left, not even
// the .part or the temp WAV, it is not encoded again without its tags, and
// it is skipped as encode_stopped, not as a failure.
func TestStoppingAnEncodeLeavesNoFile(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "gate", nil)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEvent(t, s, "a take encoding", encodingOf("", proto.PhaseEncode))
	id := idOf(s, "Midnight Ferry")
	awaitEvent(t, s, "Midnight Ferry encoding", encodingOf(id, proto.PhaseEncode))
	waitFor(t, func() bool { return ff.ranOn("Midnight Ferry") == 1 }, "ffmpeg run on Midnight Ferry")
	// ffmpeg opens its file as it starts: the stop has a .part to remove.
	waitFor(t, func() bool {
		parts, _ := filepath.Glob(filepath.Join(s.out, "*Midnight Ferry*.part"))
		return len(parts) == 1
	}, "Midnight Ferry's .part")
	if err := call(t, s.core, proto.MethodTrackStopEncode, proto.TrackStopEncodeParams{ID: id}, nil); err != nil {
		t.Fatal(err)
	}
	i := awaitEvent(t, s, "Midnight Ferry skipped", skippedAs(id, proto.SkipEncodeStopped))
	// It says how long it recorded: all of its 5 s (#1121).
	if ms := recordedOf(t, s, i); ms < 4500 || ms > 5100 {
		t.Errorf("skipped as recording %d ms, want its 5 s", ms)
	}
	ff.open(t)
	s.core.Wait()
	if files := filesOf(t, s.out, "Midnight Ferry"); len(files) != 0 {
		t.Errorf("left behind: %v", files)
	}
	// Once a take: run again without its tags, it would have no title.
	if runs := ff.runs(); len(runs) != 3 {
		t.Errorf("ffmpeg ran %d times on 3 takes:\n%s", len(runs), strings.Join(runs, "\n"))
	}
	for _, ev := range s.events.all() {
		if ev.Method == proto.EventError {
			t.Errorf("error event: %s", ev.Params)
		}
	}
	if saved, skipped := outcome(t, s); len(saved) != 2 || skipped["Midnight Ferry"] != proto.SkipEncodeStopped {
		t.Fatalf("saved %v skipped %v", saved, skipped)
	}
	if err := call(t, s.core, proto.MethodTrackStopEncode, proto.TrackStopEncodeParams{ID: id}, nil); code(err) != proto.CodeNotAvailable {
		t.Fatalf("stopping a take no longer on its way: %v", err)
	}
}

// A run that stopped moving through the audio is stopped, and not run again
// without its tags, which would stall the same way after as long again: the
// take fails once, as stalled (#956).
func TestAStalledEncodeIsNotRunAgainUntagged(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "stall", nil)
	s.core.ffmpeg.StallAfter = 2 * time.Second
	runWith(t, s, SessionOptions{EndOnStop: true})
	if runs := ff.runs(); len(runs) != 3 {
		t.Errorf("ffmpeg ran %d times on 3 takes, want once each:\n%s", len(runs), strings.Join(runs, "\n"))
	}
	errs := errorsOf(s)
	if len(errs) != 3 {
		t.Errorf("%d errors on 3 takes, want one each: %+v", len(errs), errs)
	}
	for _, e := range errs {
		if e.Code != proto.ErrorEncode || !strings.Contains(e.Msg, encode.ErrStalled.Error()) {
			t.Errorf("error %s %q, want an encode that stalled", e.Code, e.Msg)
		}
	}
	if strings.Contains(s.logs.String(), "tags not written") {
		t.Error("a stalled take was encoded again without its tags")
	}
	if saved, _ := outcome(t, s); len(saved) != 0 {
		t.Errorf("saved %v, though every run stalled", saved)
	}
}

// A take behind another says it waits; stopped, it is skipped at once,
// before the take ahead is done, and ffmpeg never runs on it.
func TestAWaitingTakeCanBeStopped(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "gate", nil)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEvent(t, s, "Paper Lanterns waiting", func(ev proto.Event) bool {
		id := idOf(s, "Paper Lanterns")
		return id != "" && encodingOf(id, proto.PhaseWaiting)(ev)
	})
	id := idOf(s, "Paper Lanterns")
	if err := call(t, s.core, proto.MethodTrackStopEncode, proto.TrackStopEncodeParams{ID: id}, nil); err != nil {
		t.Fatal(err)
	}
	i := awaitEvent(t, s, "Paper Lanterns skipped", skippedAs(id, proto.SkipEncodeStopped))
	// Stopped before it was read, it says no length: what it played runs
	// into the gap after the track, and the window shows the track's
	// (#1121).
	if ms := recordedOf(t, s, i); ms != 0 {
		t.Errorf("skipped as recording %d ms before it was read", ms)
	}
	for _, ev := range s.events.all() {
		if ev.Method == proto.EventTrackFinished {
			t.Fatal("the take ahead was done before the one behind it was stopped")
		}
	}
	ff.open(t)
	s.core.Wait()
	if n := ff.ranOn("Paper Lanterns"); n != 0 {
		t.Errorf("ffmpeg ran %d times on the take stopped as it waited", n)
	}
	if files := filesOf(t, s.out, "Paper Lanterns"); len(files) != 0 {
		t.Errorf("left behind: %v", files)
	}
	if saved, skipped := outcome(t, s); len(saved) != 2 || skipped["Paper Lanterns"] != proto.SkipEncodeStopped {
		t.Fatalf("saved %v skipped %v", saved, skipped)
	}
}

// track.encoding tells, twice a second, how much of the take each pass went
// through and how long it still needs, and stops before track.finished.
func TestEncodingProgressIsReported(t *testing.T) {
	// The fake goes through 2.5 s of audio in 2 s: half of Midnight Ferry.
	t.Setenv("SPYTIFY_FAKE_FFMPEG_US", "2500000")
	s, _ := fakeScenario(t, "basic", "quick", map[string]any{"recorder.normalize": true})
	runWith(t, s, SessionOptions{EndOnStop: true})
	id := idOf(s, "Midnight Ferry")
	var phases []proto.EncodePhase
	best := map[proto.EncodePhase]int{}
	count := map[proto.EncodePhase]int{}
	eta, finished := false, false
	for _, ev := range s.events.all() {
		var e proto.TrackEncodingEvent
		var f proto.TrackFinishedEvent
		switch {
		case ev.Method == proto.EventTrackFinished && ev.Decode(&f) == nil && f.ID == id:
			finished = true
		case ev.Method == proto.EventTrackEncoding && ev.Decode(&e) == nil && e.ID == id:
			if finished {
				t.Fatalf("track.encoding after track.finished: %s", ev.Params)
			}
			if len(phases) == 0 || phases[len(phases)-1] != e.Phase {
				phases = append(phases, e.Phase)
			}
			if e.Percent < best[e.Phase] {
				t.Errorf("%s went back from %d%% to %d%%", e.Phase, best[e.Phase], e.Percent)
			}
			best[e.Phase] = e.Percent
			count[e.Phase]++
			eta = eta || e.EtaS != nil
		}
	}
	if !finished {
		t.Fatalf("Midnight Ferry not saved\n%s", s.logs)
	}
	if len(phases) != 2 || phases[0] != proto.PhaseLoudness || phases[1] != proto.PhaseEncode {
		t.Fatalf("phases %v, want loudness then encode", phases)
	}
	for _, ph := range phases {
		if best[ph] < 30 || best[ph] > 60 {
			t.Errorf("%s reached %d%%, want about half", ph, best[ph])
		}
		// 2 s at about two a second, and one as the pass starts.
		if count[ph] < 3 || count[ph] > 7 {
			t.Errorf("%d events in %s's 2 s", count[ph], ph)
		}
	}
	if !eta {
		t.Error("no time left was told")
	}
}

// Quitting while a take is encoded waits for its file, unless asked to
// stop it: then the recorder goes at once and the take is not saved.
func TestShutdownWaitsForTheEncodeOrStopsIt(t *testing.T) {
	for _, stop := range []bool{false, true} {
		t.Run("stop_encodes="+strconv.FormatBool(stop), func(t *testing.T) {
			s, ff := fakeScenario(t, "basic", "gate", nil)
			if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
				t.Fatal(err)
			}
			// Every take is handed over, the first under way.
			awaitEvent(t, s, "idle session", isState(proto.StateIdle))
			awaitEvent(t, s, "a take encoding", encodingOf("", proto.PhaseEncode))
			called := make(chan struct{})
			s.core.SetShutdown(func() { close(called) })
			if err := call(t, s.core, proto.MethodCoreShutdown, proto.CoreShutdownParams{StopEncodes: stop}, nil); err != nil {
				t.Fatal(err)
			}
			if stop {
				select {
				case <-called:
				case <-time.After(20 * time.Second):
					t.Fatalf("still waiting for the encode\n%s", s.logs)
				}
				saved, skipped := outcome(t, s)
				if len(saved) != 0 || len(skipped) != 3 || skipped["Midnight Ferry"] != proto.SkipEncodeStopped {
					t.Fatalf("saved %v skipped %v", saved, skipped)
				}
				for _, title := range []string{"Midnight Ferry", "Paper Lanterns", "Golden Hour"} {
					if files := filesOf(t, s.out, title); len(files) != 0 {
						t.Errorf("left behind: %v", files)
					}
				}
				return
			}
			select {
			case <-called:
				t.Fatal("the recorder went before its takes were saved")
			case <-time.After(time.Second):
			}
			ff.open(t)
			select {
			case <-called:
			case <-time.After(30 * time.Second):
				t.Fatalf("still waiting once the encode could end\n%s", s.logs)
			}
			if saved, skipped := outcome(t, s); len(saved) != 3 || len(skipped) != 0 {
				t.Fatalf("saved %v skipped %v", saved, skipped)
			}
		})
	}
}

// track.encoding, twice a second for as long as a long take encodes, stays
// out of events.recent's last 200, where it would push out the track events
// a window that connects late rebuilds its list from; events.recent ends
// with the last one of each take still on its way.
func TestTrackEncodingStaysOutOfTheBacklog(t *testing.T) {
	c, _ := newTestCore(t, true)
	c.emit(proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-1", Title: "The Long Night"}})
	for i := range 300 {
		c.emit(proto.EventTrackEncoding, proto.TrackEncodingEvent{ID: "s-1", Phase: proto.PhaseEncode, Percent: i / 3})
	}
	recent := func() []proto.Event {
		var res proto.EventsRecentResult
		if err := call(t, c, proto.MethodEventsRecent, nil, &res); err != nil {
			t.Fatal(err)
		}
		return res.Events
	}
	got := recent()
	var last proto.TrackEncodingEvent
	if len(got) != 2 || got[0].Method != proto.EventTrackStarted || got[1].Method != proto.EventTrackEncoding || got[1].Decode(&last) != nil || last.Percent != 99 {
		t.Fatalf("events.recent: %v", got)
	}
	c.emit(proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-1"})
	if got := recent(); len(got) != 2 || got[1].Method != proto.EventTrackFinished {
		t.Fatalf("events.recent once saved: %v", got)
	}
}

// A take still on its way when the next session begins in another folder
// is indexed in its own folder, where its file is: the new folder does not
// call its track recorded, and the old one still does.
func TestATakeSavedAfterTheNextSessionBeganIsIndexedInItsFolder(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	gate := filepath.Join(t.TempDir(), "gate")
	t.Setenv("SPYTIFY_FAKE_FFMPEG", "gate")
	t.Setenv("SPYTIFY_FAKE_FFMPEG_GATE", gate)
	ff, err := encode.Find(exe)
	if err != nil {
		t.Fatal(err)
	}
	b := newBench(t, nil)
	fin := b.open(ff)
	fin.begin()
	fin.enqueue(b.wholeTake("t1", ferry))
	waitFor(t, func() bool {
		for _, ev := range b.rec.all() {
			if ev.Method == proto.EventTrackEncoding {
				return true
			}
		}
		return false
	}, "encode under way")
	other := filepath.Join(t.TempDir(), "other")
	if err := os.MkdirAll(other, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, rejected, _, err := b.store.Set(map[string]any{"output.dir": other}); err != nil || len(rejected) > 0 {
		t.Fatal(err, rejected)
	}
	fin.begin()
	if err := os.WriteFile(gate, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	fin.wait()
	if saved, skipped := b.outcome("t1"); saved != ferryName {
		t.Fatalf("saved %q, skipped %q", saved, skipped)
	}
	if b.recorded(fin, ferry) {
		t.Error("the new folder calls the track recorded, though its file is in the old one")
	}
	if idx := b.read(filepath.Join(".spytify", "recorded.jsonl")); idx != indexLine(ferryKey, filepath.Join(b.out, ferryName)) {
		t.Errorf("the old folder's index has no line for the track: %q", idx)
	}
}

// A session's takes saved after it ended go in its playlist, the one it
// named as it ended, once they are saved: with no session after it, and
// with the next one begun meanwhile, whose playlist they are not in.
func TestTakesSavedAfterTheSessionAreInItsPlaylist(t *testing.T) {
	for _, next := range []bool{false, true} {
		t.Run(map[bool]string{false: "alone", true: "next session begun"}[next], func(t *testing.T) {
			s, ff := fakeScenario(t, "basic", "gate", map[string]any{"output.playlist": true})
			if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
				t.Fatal(err)
			}
			idle := awaitEvent(t, s, "idle session", isState(proto.StateIdle))
			var st proto.SessionStateEvent
			if s.events.all()[idle].Decode(&st) != nil || st.Playlist == "" {
				t.Fatalf("the session named no playlist: %+v", st)
			}
			if next {
				if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
					t.Fatal(err)
				}
				// The player played its whole timeline in the first
				// session: the next one's capture ends as it begins, and
				// the session ends with it, sometimes before a StopSession
				// here could reach it.
				awaitEnded(t, s, 2)
			}
			ff.open(t)
			s.core.Wait()
			if saved, _ := outcome(t, s); len(saved) != 3 {
				t.Fatalf("saved %v\n%s", saved, s.logs)
			}
			data, err := os.ReadFile(st.Playlist)
			if err != nil {
				t.Fatalf("the playlist the session named: %v", err)
			}
			if n := strings.Count(string(data), "#EXTINF:"); n != 3 {
				t.Errorf("the playlist lists %d tracks, want the session's 3:\n%s", n, data)
			}
		})
	}
}

// playersInTurn gives each session the next player, the last one to every
// session after.
type playersInTurn struct {
	mu      sync.Mutex
	players []*fake.Player
	// closing, when set, runs as a capture closes, before it does: a real
	// one waits for its helper to end.
	closing func()
}

func (p *playersInTurn) New(target.Target) (capture.Capture, meta.NowPlaying, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	b := fake.NewBackend(p.players[0])
	if len(p.players) > 1 {
		p.players = p.players[1:]
	}
	if p.closing != nil {
		return slowClose{b, p.closing}, b, nil
	}
	return b, b, nil
}

func (p *playersInTurn) Probe(target.Target) []proto.Check { return nil }

// slowClose is a capture that runs closing before it closes.
type slowClose struct {
	*fake.Backend
	closing func()
}

func (c slowClose) Close() error {
	c.closing()
	return c.Backend.Close()
}

// A session starts as soon as the last one has said idle, though its
// capture takes a while longer to close: Record, clicked once the window
// says idle, starts recording.
func TestASessionStartsOnceTheLastOneSaidIdle(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "gate", nil)
	s.core.backends.(*playersInTurn).closing = func() { time.Sleep(100 * time.Millisecond) }
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEnded(t, s, 1)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatalf("a start once the last session said idle: %v", err)
	}
	// The player played its whole timeline: this session ends at once.
	awaitEnded(t, s, 2)
	ff.open(t)
	s.core.Wait()
}

// A start waits for the last session's capture only so long: one that does
// not close leaves the start refused, as while that session records.
func TestAStartGivesUpOnACaptureThatDoesNotClose(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "gate", nil)
	held := make(chan struct{})
	s.core.backends.(*playersInTurn).closing = func() { <-held }
	s.core.endingWait = 50 * time.Millisecond
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEnded(t, s, 1)
	_, err := s.core.StartSession(SessionOptions{EndOnStop: true})
	var perr *proto.Error
	if !errors.As(err, &perr) || perr.Code != proto.CodeSessionActive {
		t.Fatalf("a start while the capture does not close: %v, want CodeSessionActive", err)
	}
	close(held)
	ff.open(t)
	s.core.Wait()
}

// Each session's copies of the player's covers are its own. On Windows the
// watcher publishes each cover under a file name it uses again: a session
// that begins while the last one's takes are still encoded copies its own
// picture, which leaves the last one's alone, and the last one's copies
// going once its takes are saved leave the new one's.
func TestEachSessionKeepsItsOwnCovers(t *testing.T) {
	art := filepath.Join(t.TempDir(), "art.jpg")
	var pictures [2][]byte
	for i, name := range []string{"cover-01.jpg", "cover-02.jpg"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "covers", name))
		if err != nil {
			t.Fatal(err)
		}
		pictures[i] = b
	}
	var tls []*fake.Timeline
	for range 2 {
		tl := loadTimeline(t, "basic")
		for i := range tl.Items {
			tl.Items[i].Art = art
		}
		tls = append(tls, tl)
	}
	// The next session records the same tracks again, beside the first ones.
	s, ff := fakeSessions(t, tls, "gate", map[string]any{"tags.cover": true, "recorder.duplicates": "suffix"})
	for n, picture := range pictures {
		if n > 0 {
			nextSecond()
		}
		if err := os.WriteFile(art, picture, 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
			t.Fatal(err)
		}
		awaitEnded(t, s, n+1)
	}
	ff.open(t)
	s.core.Wait()
	var got, want []string
	for _, r := range ff.runs() {
		if _, note, ok := strings.Cut(r, " cover="); ok {
			got = append(got, note)
		} else {
			got = append(got, "none")
		}
	}
	for _, picture := range pictures {
		for range 3 {
			want = append(want, fmt.Sprintf("%08x", crc32.ChecksumIEEE(picture)))
		}
	}
	if !slices.Equal(got, want) {
		t.Fatalf("covers given to ffmpeg, a session's 3 takes then the next's:\n got %v\nwant %v\n%s", got, want, s.logs)
	}
}

// nextSecond waits for the next second: a session's ID, which its takes'
// hold, is when it began to the second.
func nextSecond() {
	time.Sleep(time.Until(time.Now().Truncate(time.Second).Add(time.Second)))
}

// ended are the idle states the sessions ended with, in turn.
func ended(s *scenario) []proto.SessionStateEvent {
	var out []proto.SessionStateEvent
	for _, ev := range s.events.all() {
		var st proto.SessionStateEvent
		if isState(proto.StateIdle)(ev) && ev.Decode(&st) == nil {
			out = append(out, st)
		}
	}
	return out
}

// awaitEnded waits until n sessions have ended.
func awaitEnded(t *testing.T, s *scenario, n int) {
	t.Helper()
	waitFor(t, func() bool { return len(ended(s)) >= n }, fmt.Sprintf("session %d ended", n))
}

// Two sessions of one minute have a playlist each when the first one's
// takes are saved after the next began: the name the first one took as it
// ended, written once they are saved, stays its own.
func TestTwoSessionsOfAMinuteHaveAPlaylistEach(t *testing.T) {
	if now := time.Now(); now.Second() >= 50 {
		time.Sleep(time.Until(now.Truncate(time.Minute).Add(time.Minute)))
	}
	tls := []*fake.Timeline{loadTimeline(t, "basic"), loadTimeline(t, "basic")}
	s, ff := fakeSessions(t, tls, "gate", map[string]any{"output.playlist": true, "recorder.duplicates": "suffix"})
	for n := range 2 {
		if n > 0 {
			nextSecond()
		}
		if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
			t.Fatal(err)
		}
		awaitEnded(t, s, n+1)
	}
	ff.open(t)
	s.core.Wait()
	states := ended(s)
	if a, b := states[0].Playlist, states[1].Playlist; a == "" || b != strings.TrimSuffix(a, ".m3u8")+" (2).m3u8" {
		t.Fatalf("the sessions named %q and %q, want the second one's with \" (2)\"", a, b)
	}
	var lists []string
	for _, st := range states {
		data, err := os.ReadFile(st.Playlist)
		if err != nil {
			t.Fatalf("the playlist a session named: %v", err)
		}
		if n := strings.Count(string(data), "#EXTINF:"); n != 3 {
			t.Errorf("%s lists %d tracks, want its session's 3:\n%s", filepath.Base(st.Playlist), n, data)
		}
		lists = append(lists, string(data))
	}
	if lists[0] == lists[1] {
		t.Errorf("both list the same files:\n%s", lists[0])
	}
}

// A take kept after the next session began goes in its own session's
// playlist, as one kept before it: with the take saved after its session,
// Keep anyway comes once it is.
func TestATakeKeptAfterTheNextSessionBeganIsInItsPlaylist(t *testing.T) {
	tls := []*fake.Timeline{farFromWhole(loadTimeline(t, "basic")), loadTimeline(t, "basic")}
	s, ff := fakeSessions(t, tls, "gate", map[string]any{"output.playlist": true})
	// Paper Lanterns starts at 6.5 s: stop 2 s into it, which leaves it to
	// keep. The next session stops before its first track.
	s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEnded(t, s, 1)
	nextSecond()
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.core.StopSession(true); err != nil {
		t.Fatal(err)
	}
	awaitEnded(t, s, 2)
	ff.open(t)
	s.core.Wait()
	id := idOf(s, "Paper Lanterns")
	if err := s.core.Keep(id); err != nil {
		t.Fatalf("keep %s: %v\n%s", id, err, s.logs)
	}
	s.core.Wait()
	named := ended(s)[0].Playlist
	data, err := os.ReadFile(named)
	if err != nil {
		t.Fatalf("the playlist the session named: %v", err)
	}
	if !strings.Contains(string(data), "Paper Lanterns (partial)") {
		t.Errorf("the kept take is not in its session's playlist:\n%s", data)
	}
}

// Each session's playlist lists its own tracks only. The last session's
// follows the core's events while its takes are still saved, a kept one
// included, and so sees the next session's tracks start and be saved.
func TestEachSessionsPlaylistListsItsOwnTracks(t *testing.T) {
	first := loadTimeline(t, "basic")
	// Midnight Ferry's track bar moved: skipped at once, left to keep,
	// while the first session's two other takes wait for ffmpeg. 5 s of
	// its 20 s play, far from whole: one nearly whole is saved by itself.
	first.Items[0].LengthMs = 20_000
	first.Items[0].SeekAtMs, first.Items[0].SeekToMs = 1000, 16_000
	tls := []*fake.Timeline{first, loadTimeline(t, "basic")}
	s, ff := fakeSessions(t, tls, "gate", map[string]any{"output.playlist": true, "recorder.duplicates": "suffix"})
	for n := range 2 {
		if n > 0 {
			nextSecond()
		}
		if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
			t.Fatal(err)
		}
		awaitEnded(t, s, n+1)
	}
	// Kept while the next session's takes wait for ffmpeg too: it is saved
	// after them.
	id := idOf(s, "Midnight Ferry")
	waitFor(t, func() bool { return s.core.Keep(id) == nil }, "the first session's take to keep")
	ff.open(t)
	s.core.Wait()
	states := ended(s)
	for i, want := range []string{"Midnight Ferry (partial)", "Golden Hour"} {
		data, err := os.ReadFile(states[i].Playlist)
		if err != nil {
			t.Fatalf("the playlist session %d named: %v", i+1, err)
		}
		if n := strings.Count(string(data), "#EXTINF:"); n != 3 || !strings.Contains(string(data), want) {
			t.Errorf("session %d's playlist lists %d tracks, want its own 3 with %q:\n%s", i+1, n, want, data)
		}
	}
}
