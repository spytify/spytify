package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

func newTestCore(t *testing.T, running bool) (*Core, *recorder) {
	t.Helper()
	return newTestCoreAt(t, running, false)
}

// newTestCoreAt plays the timeline in real time when realtime is set, so a
// session lasts until the test stops it instead of ending in milliseconds.
func newTestCoreAt(t *testing.T, running, realtime bool) (*Core, *recorder) {
	t.Helper()
	dir := t.TempDir()
	store := testStore(t, dir, map[string]any{"output.dir": filepath.Join(dir, "out")})
	tl := loadTimeline(t, "basic")
	player, err := fake.NewPlayer(tl, realtime)
	if err != nil {
		t.Fatal(err)
	}
	log, _ := NewLogger("", nil)
	c := New(Options{
		Env:      target.Env{Target: target.Target{ProcessNames: []string{"fakeplayer"}}, FFmpeg: "ffmpeg", StateDir: filepath.Join(dir, "state")},
		Store:    store,
		Log:      log,
		Backends: fakeBackends{fake.NewBackend(player)},
		FindProcess: func(target.Target) (target.Process, bool) {
			return target.Process{PID: 7, Name: "fakeplayer"}, running
		},
	})
	rec := &recorder{}
	c.SetBroadcaster(rec.add)
	return c, rec
}

func call(t *testing.T, c *Core, method string, params any, out any) error {
	t.Helper()
	var raw json.RawMessage
	if params != nil {
		raw, _ = json.Marshal(params)
	}
	res, err := c.Handle(context.Background(), method, raw)
	if err != nil {
		return err
	}
	if out != nil {
		b, _ := json.Marshal(res)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return nil
}

func code(err error) int {
	var perr *proto.Error
	if errors.As(err, &perr) {
		return perr.Code
	}
	return 0
}

func TestSettingsActions(t *testing.T) {
	c, rec := newTestCore(t, true)
	var res proto.SettingsSetResult
	if err := call(t, c, proto.MethodSettingsSet, proto.SettingsSetParams{Values: map[string]any{
		"encode.format":               "wav",
		"recorder.boundary_window_ms": 400,
		"bogus":                       1,
	}}, &res); err != nil {
		t.Fatal(err)
	}
	if len(res.Applied) != 2 || res.Rejected["bogus"] == "" {
		t.Fatalf("set result %+v", res)
	}
	var changed proto.SettingsValues
	for _, ev := range rec.all() {
		if ev.Method == proto.EventSettingsChanged {
			_ = ev.Decode(&changed)
		}
	}
	if changed.Values["encode.format"] != "wav" || changed.Values["recorder.boundary_window_ms"] != float64(400) {
		t.Fatalf("settings.changed = %+v", changed.Values)
	}

	var got proto.SettingsValues
	if err := call(t, c, proto.MethodSettingsGet, proto.SettingsGetParams{Keys: []string{"encode.format", "recorder.boundary_window_ms"}}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Values["encode.format"] != "wav" || got.Values["recorder.boundary_window_ms"] != float64(400) {
		t.Fatalf("get = %+v", got.Values)
	}
	if err := call(t, c, proto.MethodSettingsGet, proto.SettingsGetParams{Keys: []string{"nope"}}, nil); code(err) != proto.CodeInvalidParams {
		t.Fatalf("unknown key: %v", err)
	}
	if err := call(t, c, proto.MethodSettingsReset, proto.SettingsResetParams{Prefix: "encode"}, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(t, c, proto.MethodSettingsGet, proto.SettingsGetParams{Keys: []string{"encode.format"}}, &got); err != nil || got.Values["encode.format"] != "mp3" {
		t.Fatalf("after reset: %+v %v", got.Values, err)
	}
}

func TestSessionErrors(t *testing.T) {
	// Without ffmpeg, session.start refuses before it looks for the player.
	testkit.Need(t, "ffmpeg", encode.Find)
	c, _ := newTestCore(t, false)
	if err := call(t, c, proto.MethodSessionStart, nil, nil); code(err) != proto.CodeTargetNotRunning {
		t.Fatalf("start without player: %v", err)
	}
	if err := call(t, c, proto.MethodSessionStop, nil, nil); code(err) != proto.CodeNoSession {
		t.Fatalf("stop without session: %v", err)
	}
	var st proto.SessionStatusResult
	if err := call(t, c, proto.MethodSessionStatus, nil, &st); err != nil || st.State != proto.StateIdle {
		t.Fatalf("status: %+v %v", st, err)
	}
	if err := call(t, c, proto.MethodPlayerControl, proto.PlayerControlParams{Cmd: "rewind"}, nil); code(err) != proto.CodeInvalidParams {
		t.Fatalf("bad control: %v", err)
	}
	if err := call(t, c, "no.such", nil, nil); code(err) != proto.CodeMethodNotFound {
		t.Fatalf("unknown method: %v", err)
	}
	if err := call(t, c, proto.MethodSessionStart, json.RawMessage(`{"single_track":"yes"}`), nil); code(err) != proto.CodeInvalidParams {
		t.Fatalf("bad params: %v", err)
	}
}

// track.keep, as the window and spytify-cli keep send it, saves the take
// held for it as "<title> (partial)", and refuses a take that is not held
// (#547).
func TestTrackKeepSavesTheHeldTake(t *testing.T) {
	tl := farFromWhole(loadTimeline(t, "basic"))
	s := newScenario(t, tl, nil)
	// Paper Lanterns starts at 6.5 s: stop 2 s into it.
	s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
	runWith(t, s, SessionOptions{EndOnStop: true})
	if err := call(t, s.core, proto.MethodTrackKeep, proto.TrackKeepParams{ID: "another"}, nil); code(err) != proto.CodeNotAvailable {
		t.Fatalf("track.keep of a take not held: %v, want code %d", err, proto.CodeNotAvailable)
	}
	id := idOf(s, "Paper Lanterns")
	if err := call(t, s.core, proto.MethodTrackKeep, proto.TrackKeepParams{ID: id}, nil); err != nil {
		t.Fatal(err)
	}
	if f := finished(t, s, id); !f.Partial || !strings.HasSuffix(f.Path, "Paper Lanterns (partial).wav") {
		t.Fatalf("kept %+v", f)
	}
}

func TestSecondStartIsRefused(t *testing.T) {
	if testing.Short() {
		t.Skip()
	}
	c, _ := newTestCoreAt(t, true, true)
	if c.ffErr != nil {
		t.Skip(c.ffErr)
	}
	rec := &recorder{}
	c.SetBroadcaster(rec.add)
	if err := call(t, c, proto.MethodSessionStart, nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := call(t, c, proto.MethodSessionStart, nil, nil); code(err) != proto.CodeSessionActive {
		t.Fatalf("second start: %v", err)
	}
	// A client learns that a session runs from its first state event.
	deadline := time.Now().Add(5 * time.Second)
	for !announced(rec.all(), proto.StateWaiting) {
		if time.Now().After(deadline) {
			t.Fatalf("no session.state waiting announced: %+v", rec.all())
		}
		time.Sleep(10 * time.Millisecond)
	}
	var stop proto.SessionStopResult
	if err := call(t, c, proto.MethodSessionStop, proto.SessionStopParams{Now: true}, &stop); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	var st proto.SessionStatusResult
	if err := call(t, c, proto.MethodSessionStatus, nil, &st); err != nil || st.State != proto.StateIdle {
		t.Fatalf("after stop: %+v %v", st, err)
	}
}

// gatedBackends holds each start in New, where a real player's backends take
// a second or more to open, until n starts are there or wait has passed.
// Each start gets its own fake player playing the same timeline, as two
// sessions would each hear the one player.
type gatedBackends struct {
	tl   *fake.Timeline
	n    int
	wait time.Duration

	mu    sync.Mutex
	calls int
	all   chan struct{}
}

func (g *gatedBackends) New(target.Target) (capture.Capture, meta.NowPlaying, error) {
	g.mu.Lock()
	g.calls++
	if g.calls == g.n {
		close(g.all)
	}
	g.mu.Unlock()
	select {
	case <-g.all:
	case <-time.After(g.wait):
	}
	p, err := fake.NewPlayer(g.tl, false)
	if err != nil {
		return nil, nil, err
	}
	b := fake.NewBackend(p)
	return b, b, nil
}

func (g *gatedBackends) Probe(target.Target) []proto.Check { return nil }

// Record clicked twice before the first session announced itself sent two
// session.start (#969, #970): both passed the check for a running session,
// and two sessions recorded the same tracks to the same files, each saving
// or removing what the other was still writing.
func TestTwoStartsAtOnceRunOneSession(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	dir := t.TempDir()
	store := testStore(t, dir, map[string]any{"output.dir": filepath.Join(dir, "out")})
	gate := &gatedBackends{tl: loadTimeline(t, "basic"), n: 2, wait: 2 * time.Second, all: make(chan struct{})}
	log, _ := NewLogger("", nil)
	c := New(Options{
		Env:      target.Env{Target: target.Target{ProcessNames: []string{"fakeplayer"}}, FFmpeg: "ffmpeg", StateDir: filepath.Join(dir, "state")},
		Store:    store,
		Log:      log,
		Backends: gate,
		FindProcess: func(target.Target) (target.Process, bool) {
			return target.Process{PID: 7, Name: "fakeplayer"}, true
		},
	})
	rec := &recorder{}
	c.SetBroadcaster(rec.add)

	errs := make([]error, 2)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = c.Handle(context.Background(), proto.MethodSessionStart, nil)
		}()
	}
	wg.Wait()
	started, refused := 0, 0
	for _, err := range errs {
		switch {
		case err == nil:
			started++
		case code(err) == proto.CodeSessionActive:
			refused++
		default:
			t.Errorf("start: %v", err)
		}
	}
	// Each session started ends once the timeline has played.
	deadline := time.Now().Add(20 * time.Second)
	for idle(rec.all()) < started && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	c.Wait()
	if started != 1 || refused != 1 {
		t.Fatalf("two starts at once: %d sessions started, %d refused; want 1 and 1", started, refused)
	}
	gate.mu.Lock()
	defer gate.mu.Unlock()
	if gate.calls != 1 {
		t.Fatalf("the player's backends were opened %d times, want once", gate.calls)
	}
}

// idle counts the sessions that ended.
func idle(events []proto.Event) int {
	n := 0
	for _, ev := range events {
		var e proto.SessionStateEvent
		if ev.Method == proto.EventSessionState && ev.Decode(&e) == nil && e.State == proto.StateIdle {
			n++
		}
	}
	return n
}

func TestCoreInfoAndLogs(t *testing.T) {
	c, _ := newTestCore(t, true)
	c.Startup()
	var info proto.CoreInfoResult
	if err := call(t, c, proto.MethodCoreInfo, nil, &info); err != nil {
		t.Fatal(err)
	}
	if info.Protocol != proto.Protocol || info.Target.Process != "fakeplayer" {
		t.Fatalf("info = %+v", info)
	}
	if wantMPRIS := runtime.GOOS == "linux"; (info.Target.MPRIS == "org.mpris.MediaPlayer2.fakeplayer") != wantMPRIS {
		t.Fatalf("MPRIS name %q on %s", info.Target.MPRIS, runtime.GOOS)
	}
	checks := map[string]bool{}
	for _, ch := range info.Checks {
		checks[ch.Name] = ch.OK
	}
	if !checks["target configured"] || !checks["player running"] || !checks["output folder writable"] {
		t.Fatalf("checks = %+v", info.Checks)
	}
	// The window words each check from its ID and Args: as the recorder
	// names it, and as its detail says.
	for _, c := range info.Checks {
		if got := model.CheckDetail(c, runtime.GOOS); c.ID == "" || got != c.Detail {
			t.Errorf("%s (%q) reads %q, the recorder says %q", c.ID, c.Name, got, c.Detail)
		}
		if got := model.CheckName(c); c.OK && got != c.Name {
			t.Errorf("a passing %s is named %q, the recorder says %q", c.ID, got, c.Name)
		}
	}
	var tail proto.LogTailResult
	if err := call(t, c, proto.MethodLogTail, proto.LogTailParams{Lines: 50}, &tail); err != nil {
		t.Fatal(err)
	}
	if len(tail.Lines) == 0 || tail.Lines[0].Msg != "target process=fakeplayer mpris=org.mpris.MediaPlayer2.fakeplayer bundle=" {
		t.Fatalf("first log line = %+v", tail.Lines)
	}
	var recent proto.EventsRecentResult
	if err := call(t, c, proto.MethodEventsRecent, nil, &recent); err != nil {
		t.Fatal(err)
	}
	for _, ev := range recent.Events {
		if ev.Method == proto.EventLog {
			t.Fatalf("a log line is in the recent events: %s", ev.Params)
		}
	}
}

func TestLogLinesDoNotPushTrackEventsOutOfTheBacklog(t *testing.T) {
	c, _ := newTestCore(t, true)
	c.emit(proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "a"}})
	for i := range 2 * recentEvents {
		c.log.Debugf("line %d", i)
	}
	var recent proto.EventsRecentResult
	if err := call(t, c, proto.MethodEventsRecent, nil, &recent); err != nil {
		t.Fatal(err)
	}
	if len(recent.Events) != 1 || recent.Events[0].Method != proto.EventTrackStarted {
		t.Fatalf("the backlog holds %d events, the track event should be the only one", len(recent.Events))
	}
}

func announced(events []proto.Event, st proto.SessionState) bool {
	for _, ev := range events {
		var e proto.SessionStateEvent
		if ev.Method == proto.EventSessionState && ev.Decode(&e) == nil && e.State == st {
			return true
		}
	}
	return false
}

func TestPlayerLaunch(t *testing.T) {
	c, _ := newTestCore(t, true)
	if err := call(t, c, proto.MethodPlayerLaunch, nil, nil); err != nil {
		t.Fatalf("launch while running: %v", err)
	}
	c, _ = newTestCore(t, false)
	marker := filepath.Join(t.TempDir(), "launched")
	c.env.Target.Launch = "touch " + marker
	if runtime.GOOS == "windows" {
		c.env.Target.Launch = "type nul > " + marker
	}
	if err := call(t, c, proto.MethodPlayerLaunch, nil, nil); err != nil {
		t.Fatalf("launch: %v", err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("SPYTIFY_TARGET_LAUNCH did not run")
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// A run stopped by force (a crash, kill -9, a power cut) leaves its takes
// in the temp folder; the next run removes them. A file written in the
// last minutes stays: another computer may record to the same folder.
func TestTempFilesLeftByAnEarlierRunAreRemoved(t *testing.T) {
	c, _ := newTestCore(t, false)
	tmp := filepath.Join(c.store.Values().Path(settings.OutputDir), ".spytify")
	if err := os.MkdirAll(tmp, 0o755); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Hour)
	for name, stale := range map[string]bool{"20261027-101500-1.wav": true, "cover-0.jpg": true, "20261027-111500-1.wav": false, "recorded.jsonl": false} {
		p := filepath.Join(tmp, name)
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		if stale || name == "recorded.jsonl" {
			if err := os.Chtimes(p, old, old); err != nil {
				t.Fatal(err)
			}
		}
	}
	c.Startup()
	for name, gone := range map[string]bool{"20261027-101500-1.wav": true, "cover-0.jpg": true, "20261027-111500-1.wav": false, "recorded.jsonl": false} {
		_, err := os.Stat(filepath.Join(tmp, name))
		if gone && err == nil {
			t.Errorf("%s is still there", name)
		}
		if !gone && err != nil {
			t.Errorf("%s went: %v", name, err)
		}
	}
}

// ffmpeg that Windows' application control refused to run fails its check
// as blocked; ffmpeg that could not be found fails it with no args (#935).
func TestABlockedFFmpegFailsItsCheckAsBlocked(t *testing.T) {
	c, _ := newTestCore(t, true)
	ffmpegCheck := func(err error) proto.Check {
		t.Helper()
		c.ffmpeg, c.ffErr = nil, err
		for _, ch := range c.Info().Checks {
			if ch.ID == proto.CheckFFmpeg {
				return ch
			}
		}
		t.Fatal("no ffmpeg check")
		return proto.Check{}
	}
	blocked := fmt.Errorf("%w: %w", encode.ErrBlocked, encode.ErrMissing)
	if ch := ffmpegCheck(blocked); ch.OK || !slices.Equal(ch.Args, []string{"blocked"}) {
		t.Errorf("check %+v, want it failing as blocked", ch)
	}
	if ch := ffmpegCheck(encode.ErrMissing); ch.OK || len(ch.Args) != 0 {
		t.Errorf("check %+v, want it failing, not blocked", ch)
	}
}

// ffmpeg found at startup that no longer runs, removed by an antivirus
// say, fails the encoder check with why it did not run, not as a build
// without the encoder (#972).
func TestAnFFmpegThatDoesNotRunFailsTheEncoderCheckWithWhy(t *testing.T) {
	c, _ := newTestCore(t, true)
	gone := filepath.Join(t.TempDir(), "ffmpeg.exe")
	c.ffmpeg, c.ffErr = &encode.FFmpeg{Path: gone, Version: "ffmpeg version 9.0.2"}, nil
	var check *proto.Check
	for _, ch := range c.Info().Checks {
		if ch.ID == proto.CheckEncoder {
			check = &ch
		}
	}
	if check == nil {
		t.Fatal("no encoder check")
	}
	if check.OK || !slices.Equal(check.Args, []string{"libmp3lame", "mp3", "not_run"}) {
		t.Errorf("check %+v, want it failing as ffmpeg that did not run", *check)
	}
	if !strings.HasPrefix(check.Detail, "ffmpeg could not run: ") || !strings.Contains(check.Detail, gone) {
		t.Errorf("detail %q, want ffmpeg could not run, with its path and why", check.Detail)
	}
	if got := model.CheckDetail(*check, runtime.GOOS); got != check.Detail {
		t.Errorf("the window reads %q, want the recorder's %q", got, check.Detail)
	}
}
