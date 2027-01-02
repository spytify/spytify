package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/place"
	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/link"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// diagnostics opens the diagnostics' dialog and returns it.
func diagnostics(t *testing.T, a *App) fyne.CanvasObject {
	t.Helper()
	a.showDiagnostics()
	return overlay(t, a)
}

// sendButton is the Send to the developers button of the diagnostics'
// dialog, which shows.
func sendButton(t *testing.T, a *App) *widget.Button {
	t.Helper()
	found := buttons(overlay(t, a), lang.SendToDevelopers)
	if len(found) != 1 {
		t.Fatalf("%d Send to the developers buttons", len(found))
	}
	return found[0]
}

// A failed start leaves as its kind only: the message holds paths.
func TestStartErrorKinds(t *testing.T) {
	for err, want := range map[error]string{
		link.ErrInArchive: "in archive",
		link.ErrNoDaemon:  "not found",
		errNoAnswer:       "no answer",
		&fs.PathError{Op: "fork/exec", Path: "/x/spytifyd", Err: fs.ErrNotExist}: "not found",
		errors.New("spytifyd stopped: listen: address already in use"):           "failed",
		// What spytifyd said as it stopped is its own: it found itself.
		errors.New("spytifyd stopped: ffmpeg not found"):               "failed",
		errors.New("spytifyd stopped: open config.toml: no such file"): "failed",
	} {
		if got := startErrorKind(err); got != want {
			t.Errorf("startErrorKind(%q) = %q, want %q", err, got, want)
		}
	}
}

// A recorder found nowhere leaves its kind with what its start saw, the
// lines its log got since and not those before, which can name tracks, and
// no path.
func TestARecorderThatDidNotStartLeavesWhatItsStartSaw(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	t.Setenv("PATH", t.TempDir())
	log := filepath.Join(a.opts.StateDir, "spytifyd.log")
	old := time.Now().Add(-time.Hour).Format(time.RFC3339Nano) + " info  saved Neon Harbor - Midnight Ferry\n"
	if err := os.WriteFile(log, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	err := a.link.StartDaemon()
	f, ferr := os.OpenFile(log, os.O_APPEND|os.O_WRONLY, 0)
	if ferr != nil {
		t.Fatal(ferr)
	}
	fmt.Fprintf(f, "%s error spytifyd: config: player not set\n", time.Now().Format(time.RFC3339Nano))
	f.Close()
	a.startFailed(err)
	a.reports.Wait()
	ev := srv.Wait(t, "event", 1)[0].JSON()
	if ev["message"] != "blocked: recorder_start" {
		t.Errorf("sent %v", ev["message"])
	}
	contexts, _ := ev["contexts"].(map[string]any)
	problem, _ := contexts["problem"].(map[string]any)
	if d := problem["detail"]; d != "not found" && d != "in archive" {
		t.Errorf("detail %v", d)
	}
	if problem["start.found"] != "none" || problem["start.started"] != "false" || problem["start.socket_exists"] != "false" || problem["start.waited_ms"] == nil {
		t.Errorf("problem %v", problem)
	}
	if problem["start.beside"] != "none" {
		t.Errorf("beside %v", problem["start.beside"])
	}
	tail, _ := problem["start.log_tail"].(string)
	if !strings.Contains(tail, "player not set") || strings.Contains(tail, "Neon Harbor") {
		t.Errorf("log tail %q", tail)
	}
	// The launch log, which every computer sends, says as much, but for
	// what the recorder wrote. The window got ready before: its launch log
	// came first.
	var launch map[string]string
	eventually(t, "no launch log of the failed start", func() bool {
		for _, l := range srv.Logs() {
			if l.Body == "launch" && l.Attrs["ready"] == "false" {
				launch = l.Attrs
				return true
			}
		}
		return false
	})
	for k, want := range map[string]string{"start.found": "none", "start.started": "false", "start.exited": "false", "start.socket_exists": "false", "start.beside": "none"} {
		if launch[k] != want {
			t.Errorf("launch %s = %q, want %q", k, launch[k], want)
		}
	}
	if launch["start.waited_ms"] == "" || launch["start.in_temp"] == "" {
		t.Errorf("launch %v", launch)
	}
	for _, k := range []string{"start.errno", "start.exit_code", "start.slow_steps", "start.stderr", "start.log_tail"} {
		if _, ok := launch[k]; ok {
			t.Errorf("launch has %s: %v", k, launch)
		}
	}
	for k, v := range problem {
		if s, _ := v.(string); strings.Contains(s, a.opts.StateDir) {
			t.Errorf("%s holds a path: %q", k, s)
		}
	}
}

// A recorder that started but did not answer names, in the launch log and
// the problem, the steps it said it was still in, each once and in order:
// what it waited on (SPYTIFY-6). A line that only holds those words, as a
// track's title can, is not one of them.
func TestARecorderThatDidNotAnswerNamesTheStepItWaitedOn(t *testing.T) {
	a, _, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	ts := time.Now().Format(time.RFC3339Nano)
	stderr := strings.Join([]string{
		ts + " info  target: the player",
		ts + " info  still in records after 3s: reading the list of tracks recorded to the output folder",
		ts + " info  records took 18.2s: reading the list of tracks recorded to the output folder",
		ts + " info  saved still in love after midnight: 4m0s",
		ts + " info  still in temp-sweep after 3s: looking for temporary files an earlier run left in the output folder",
		ts + " info  still in records after 3s: reading the list of tracks recorded to the output folder",
	}, "\r\n") + "\r\n"
	s := link.Start{At: time.Now(), Found: "next to the app", ExeBytes: 9 << 20, Started: true, Stderr: stderr}
	launch := launchStartFacts(s, 16515*time.Millisecond)
	for k, want := range map[string]any{
		"start.found": "next to the app", "start.in_temp": false, "start.started": true, "start.exited": false,
		"start.socket_exists": false, "start.waited_ms": int64(16515), "start.slow_steps": "records,temp-sweep",
	} {
		if launch[k] != want {
			t.Errorf("launch %s = %#v, want %#v", k, launch[k], want)
		}
	}
	for _, k := range []string{"start.errno", "start.exit_code", "start.beside"} {
		if _, ok := launch[k]; ok {
			t.Errorf("launch has %s: %v", k, launch)
		}
	}
	if got := a.startFacts(s, 16515*time.Millisecond)["start.slow_steps"]; got != "records,temp-sweep" {
		t.Errorf("problem slow steps %q", got)
	}
	// A start Windows refused says its error code; one that stopped, how.
	launch = launchStartFacts(link.Start{At: time.Now(), Found: "next to the app", Errno: 4551}, time.Second)
	if launch["start.errno"] != int64(4551) || launch["start.slow_steps"] != nil {
		t.Errorf("refused %v", launch)
	}
	launch = launchStartFacts(link.Start{At: time.Now(), Found: "next to the app", Started: true, Exited: true, ExitCode: 3}, time.Second)
	if launch["start.exit_code"] != 3 {
		t.Errorf("stopped %v", launch)
	}
	launch = launchStartFacts(link.Start{At: time.Now(), Found: "none", Beside: []string{"spytify-cli", "spytify-tap"}}, time.Second)
	if launch["start.beside"] != "spytify-cli,spytify-tap" {
		t.Errorf("missing %v", launch)
	}
	if launchStartFacts(link.Start{}, 0) != nil {
		t.Error("facts of a start never made")
	}
}

// A recorder that stopped at once leaves how, and the last 5 lines it
// wrote, their end within 1000 bytes.
func TestStartFactsOfARecorderThatStopped(t *testing.T) {
	a, _, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	var stderr []string
	for i := 1; i <= 8; i++ {
		stderr = append(stderr, fmt.Sprintf("spytifyd: line %d", i))
	}
	stderr = append(stderr, "spytifyd: "+strings.Repeat("é", 600))
	facts := a.startFacts(link.Start{At: time.Now(), Found: "next to the app", ExeBytes: 9 << 20, Started: true, Exited: true,
		ExitCode: 3221225781, Err: "exit status 3221225781", Stderr: strings.Join(stderr, "\r\n") + "\r\n"}, 40*time.Millisecond)
	for k, want := range map[string]string{
		"start.found": "next to the app", "start.exe_bytes": "9437184", "start.started": "true", "start.exited": "true",
		"start.exit_code": "3221225781", "start.error": "exit status 3221225781", "start.waited_ms": "40",
	} {
		if facts[k] != want {
			t.Errorf("%s = %q, want %q", k, facts[k], want)
		}
	}
	if _, ok := facts["start.errno"]; ok {
		t.Error("an errno with none")
	}
	if _, ok := facts["start.log_tail"]; ok {
		t.Error("a log tail with no log")
	}
	got := facts["start.stderr"]
	if len(got) > 1000 || !utf8.ValidString(got) || strings.Contains(got, "line 5") || !strings.HasSuffix(got, "éé") {
		t.Errorf("stderr %d bytes: %q", len(got), got)
	}
	if got := lastLines("a\nb\nc\nd\ne\nf\n", 5, 1000); got != "b\nc\nd\ne\nf" {
		t.Errorf("last lines %q", got)
	}
}

// With the bug tracker on, the recording counts leave: each track saved or
// skipped and how each start was cut, with no names.
func TestRecordingCountsLeave(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-1", Artist: "Neon Harbor", Title: "Midnight Ferry", LengthMs: 200000},
		Cut: &proto.TrackCut{Kind: "boundary", By: "silence", OffsetMs: -480}}))
	m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-1", Path: "/music/Neon Harbor - Midnight Ferry.flac", Timings: &proto.FinishTimings{Format: "flac", EncodeMs: 900, TotalMs: 1000}}))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-2", Reason: proto.SkipAd}))
	a.tel.Flush(2 * time.Second)
	got := map[string]fakesentry.Metric{}
	eventually(t, "fewer than 3 metrics", func() bool {
		for _, mt := range srv.Metrics() {
			got[mt.Name] = mt
		}
		return len(got) >= 3
	})
	if c := got["cut.offset"]; c.Type != "distribution" || c.Value != -480 || c.Attrs["kind"] != "boundary" || c.Attrs["by"] != "silence" {
		t.Errorf("cut.offset %+v", c)
	}
	if s := got["track.saved"]; s.Type != "counter" || s.Value != 1 || s.Attrs["format"] != "flac" {
		t.Errorf("track.saved %+v", s)
	}
	if s := got["track.skipped"]; s.Type != "counter" || s.Value != 1 || s.Attrs["reason"] != "ad" {
		t.Errorf("track.skipped %+v", s)
	}
	for _, mt := range got {
		for k, v := range mt.Attrs {
			if strings.Contains(v, "Neon") || strings.Contains(v, "Midnight") || strings.Contains(v, "/music") {
				t.Errorf("%s names the track in %s: %q", mt.Name, k, v)
			}
		}
	}
}

// The diagnostics offer to send the checks only when one fails, and send
// them on the click, with the comment.
func TestSendToTheDevelopers(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	a.showTab(tabLogs)
	a.render()
	if b := buttons(diagnostics(t, a), lang.SendToDevelopers); len(b) != 0 {
		t.Fatal("a Send button while every check passes")
	}
	failCheck(a, m)
	snapshot(t, a, "privacy-diagnostics")
	if s := a.screens[tabLogs].(*logsScreen).checksScroll; s.Content.Size().Height == 0 || s.Offset.Y+s.Size().Height < s.Content.Size().Height {
		t.Error("the checks are not scrolled down to the one that fails")
	}
	if send := sendButton(t, a); send.Disabled() || contains(texts(overlay(t, a)), lang.TrackerOptedOut) {
		t.Fatalf("Send to the developers: disabled %v, the dialog %v", send.Disabled(), texts(overlay(t, a)))
	}
	tapButton(t, overlay(t, a), lang.SendToDevelopers)
	snapshot(t, a, "privacy-send-checks")
	tapButton(t, overlay(t, a), lang.Send)
	ev := srv.Wait(t, "event", 1)[0].JSON()
	if ev["message"] != "stuck: ffmpeg found" {
		t.Errorf("sent %v", ev["message"])
	}
}

// The output folder leaves a report as <output>: its name is the user's
// own, which can be theirs.
func TestReportsLeaveTheOutputFolderOut(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	dir := filepath.Join(t.TempDir(), "Mixtapes")
	m.Apply(event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{"output.dir": dir}}))
	a.render()
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorTempFile, Msg: "open " + filepath.Join(dir, ".spytify", "a.wav") + ": not found"}))
	ev := reported(t, a, srv).JSON()
	contexts, _ := ev["contexts"].(map[string]any)
	problem, _ := contexts["problem"].(map[string]any)
	if want := "open " + filepath.Join("<output>", ".spytify", "a.wav") + ": not found"; problem["detail"] != want {
		t.Errorf("detail %v, want %q", problem["detail"], want)
	}
}

// An output device too poor to record from, a Bluetooth headset in a
// call, is the user's to change, not a bug: it leaves no report.
func TestALowQualityDeviceLeavesNoReport(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Msg: "The player plays to a device at 16 kHz mono"}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "No audio from the player for 10 s"}))
	reported(t, a, srv)
	quiet(a, srv)
	for _, item := range srv.Items("event") {
		if ev := item.JSON(); ev["message"] != "blocked: capture_stalled" {
			t.Errorf("reported %v", ev["message"])
		}
	}
}

// A session with no timeline is reported with the facts the recorder
// gave, and shows no warning in the window (#933).
func TestANoTimelineIsReportedWithItsFacts(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorNoTimeline, Msg: "the player's media session had no timeline for 2 reads",
		Facts: map[string]string{"smtc.reads": "2", "smtc.since_wake_s": "90"}}))
	ev := reported(t, a, srv).JSON()
	contexts, _ := ev["contexts"].(map[string]any)
	problem, _ := contexts["problem"].(map[string]any)
	if ev["message"] != "blocked: no_timeline" || problem["smtc.reads"] != "2" || problem["smtc.since_wake_s"] != "90" {
		t.Errorf("reported %v, problem %v", ev["message"], problem)
	}
	if e := m.Snapshot().LastError; e != nil {
		t.Errorf("warning %+v", e)
	}
}

// Every launch says where the output folder is, written to or not: what
// share of them a fix would reach.
func TestTheLaunchSaysWhereTheOutputFolderIs(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	in := info()
	in.Checks = append(in.Checks, proto.Check{ID: proto.CheckOutputWritable, Name: "output folder writable", OK: true, Detail: "/music",
		Facts: map[string]string{"output.drive": "fixed", "output.cloud": "OneDrive"}})
	m.SetConn(model.Connected, "")
	m.SetInfo(in)
	values := defaults()
	values[trackerKey] = true
	m.SetSettings(values)
	a.render()
	a.reports.Wait()
	a.tel.Flush(2 * time.Second)
	if l := launchLog(t, srv); l.Attrs["output.drive"] != "fixed" || l.Attrs["output.cloud"] != "OneDrive" {
		t.Errorf("launch %v", l.Attrs)
	}
}

// Every launch says where the app runs from, as its crashes do: what
// share of them a drive that fails the app would reach.
func TestTheLaunchSaysWhereTheAppRunsFrom(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	m.SetConn(model.Connected, "")
	m.SetInfo(info())
	values := defaults()
	values[trackerKey] = true
	m.SetSettings(values)
	a.render()
	a.reports.Wait()
	a.tel.Flush(2 * time.Second)
	l := launchLog(t, srv)
	for k, v := range place.Program() {
		if l.Attrs[k] != v {
			t.Errorf("%s = %q, want %q", k, l.Attrs[k], v)
		}
	}
	if l.Attrs["exe.known"] == "" || l.Attrs["exe.cloud"] == "" {
		t.Errorf("launch %v", l.Attrs)
	}
}

// The tests below pin, input by input, what the app's half of the bug
// tracker sends today: the tracker's breadcrumbs, counts, steps and
// timings for each recorder event, the notes of what the user did, and
// the launch report.

// trackerApp is an app with its bug tracker on, connected to a recorder
// whose checks pass, reporting to a fake Sentry.
func trackerApp(t *testing.T) (*App, *fakesentry.Server) {
	t.Helper()
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	return a, srv
}

// crumb is a breadcrumb as it left: its category, message and data as
// JSON, "" for none.
type crumb struct{ category, message, data string }

// crumbsOf are the breadcrumbs of the event ev of the categories given.
func crumbsOf(ev map[string]any, categories ...string) []crumb {
	list, _ := ev["breadcrumbs"].([]any)
	var out []crumb
	for _, c := range list {
		m, _ := c.(map[string]any)
		category, _ := m["category"].(string)
		if !slices.Contains(categories, category) {
			continue
		}
		message, _ := m["message"].(string)
		var data string
		if d, ok := m["data"].(map[string]any); ok && len(d) > 0 {
			b, _ := json.Marshal(d)
			data = string(b)
		}
		out = append(out, crumb{category, message, data})
	}
	return out
}

// stepsOf are the steps the bug tracker sent, sorted.
func stepsOf(srv *fakesentry.Server) []string {
	var steps []string
	for _, l := range srv.Logs() {
		if l.Body == "step" {
			steps = append(steps, l.Attrs["step"])
		}
	}
	sort.Strings(steps)
	return steps
}

// metricsOf are the metric samples sent, as "name type value attrs",
// sorted: the attributes the app gives, not the system nor those Sentry's
// SDK adds to every sample.
func metricsOf(srv *fakesentry.Server) []string {
	var out []string
	for _, m := range srv.Metrics() {
		attrs := maps.Clone(m.Attrs)
		maps.DeleteFunc(attrs, func(k, _ string) bool { return k == "os" || k == "user.id" || strings.HasPrefix(k, "sentry.") })
		b, _ := json.Marshal(attrs)
		out = append(out, fmt.Sprintf("%s %s %v %s", m.Name, m.Type, m.Value, b))
	}
	sort.Strings(out)
	return out
}

// transactions are the timings sent named name.
func transactions(srv *fakesentry.Server, name string) []map[string]any {
	var out []map[string]any
	for _, it := range srv.Items("transaction") {
		if tx := it.JSON(); tx["transaction"] == name {
			out = append(out, tx)
		}
	}
	return out
}

// timeOf reads a timestamp as Sentry's SDK writes it: an RFC 3339 string,
// or seconds since 1970.
func timeOf(t *testing.T, v any) time.Time {
	t.Helper()
	switch v := v.(type) {
	case string:
		at, err := time.Parse(time.RFC3339Nano, v)
		if err != nil {
			t.Fatal(err)
		}
		return at
	case float64:
		sec := int64(v)
		return time.Unix(sec, int64((v-float64(sec))*1e9))
	}
	t.Fatalf("timestamp %#v", v)
	return time.Time{}
}

// spansOf are a timing's spans as "op from-to", in milliseconds from the
// timing's start, and its length.
func spansOf(t *testing.T, tx map[string]any) (spans []string, length int64) {
	t.Helper()
	start := timeOf(t, tx["start_timestamp"])
	list, _ := tx["spans"].([]any)
	for _, s := range list {
		sp := s.(map[string]any)
		spans = append(spans, fmt.Sprintf("%s %d-%d", sp["op"],
			timeOf(t, sp["start_timestamp"]).Sub(start).Milliseconds(), timeOf(t, sp["timestamp"]).Sub(start).Milliseconds()))
	}
	return spans, timeOf(t, tx["timestamp"]).Sub(start).Milliseconds()
}

// The tracker leaves a breadcrumb per recorder event it knows, its data
// naming no track, and nothing for one it cannot read or does not know.
// The first sound over -60 dBFS is a step, as the first track saved, not
// kept; each track saved, kept or skipped is counted, each cut measured,
// each save with its timings timed; an error is reported only for the
// codes worth it.
func TestTheTrackerTurnsEachEventIntoBreadcrumbsAndCounts(t *testing.T) {
	a, srv := trackerApp(t)
	unread := func(method string) proto.Event { return proto.Event{Method: method, Params: json.RawMessage(`[1]`)} }
	for _, ev := range []proto.Event{
		unread(proto.EventLevel),
		event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -70}),
		event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -60}),
		event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -12}),
		event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -3}),
		unread(proto.EventSessionState),
		event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}),
		unread(proto.EventTargetState),
		event(t, proto.EventTargetState, proto.TargetStateEvent{Running: true}),
		event(t, proto.EventTargetState, proto.TargetStateEvent{Running: false}),
		unread(proto.EventTrackStarted),
		event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-1", Artist: "Neon Harbor", Title: "Midnight Ferry", LengthMs: 200999}}),
		event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-2", LengthMs: 999},
			Cut: &proto.TrackCut{Kind: "boundary", By: "silence", OffsetMs: -480}}),
		unread(proto.EventTrackFinished),
		event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-1", Path: "/music/Neon Harbor - Midnight Ferry.flac", Tagged: true,
			Timings: &proto.FinishTimings{Format: "flac", EncodeMs: 900, TotalMs: 1000}}),
		event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-2", Partial: true, Timings: &proto.FinishTimings{Format: "mp3", TotalMs: 10}}),
		event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-3", Partial: true}),
		event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-4"}),
		unread(proto.EventTrackSkipped),
		event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-5", Reason: proto.SkipAd}),
		unread(proto.EventSettingsChanged),
		event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{"encode.format": "flac"}}),
		event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{"output.dir": `C:\Users\listener\Music`}}),
		event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{"recorder.trim_silence": true}}),
		event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{"encode.bitrate": 320}}),
		event(t, proto.EventSettingsChanged, proto.SettingsValues{}),
		event(t, proto.EventLog, proto.LogEvent{Level: "info", Msg: "saved Neon Harbor - Midnight Ferry"}),
		event(t, proto.EventTrackKeepable, map[string]any{"id": "s-6"}),
		unread(proto.EventError),
		event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: "only 10 MB free"}),
		event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "No audio from the player for 10 s", Facts: map[string]string{"capture.waited_s": "10"}}),
	} {
		a.feedTracker(ev)
	}
	ev := reported(t, a, srv).JSON()
	want := []crumb{
		{"audio", "first sound", ""},
		{"session", "recording", ""},
		{"player", "running", ""},
		{"player", "not running", ""},
		// A track's length, its format, whether it was tagged, a skip's
		// reason and a setting's new value when it can hold no name or path,
		// as PRIVACY.md lists them among the steps that led there (#1112).
		{"track", "started", `{"length_s":200}`},
		{"track", "started", `{"length_s":0}`},
		{"track", "saved", `{"format":"flac","tagged":true}`},
		{"track", "kept", `{"format":"mp3","tagged":false}`},
		{"track", "kept", `{"tagged":false}`},
		{"track", "saved", `{"tagged":false}`},
		{"track", "skipped", `{"reason":"ad"}`},
		{"settings", "encode.format", `{"value":"flac"}`},
		{"settings", "output.dir", `{"value":"changed"}`},
		{"settings", "recorder.trim_silence", `{"value":true}`},
		{"settings", "encode.bitrate", `{"value":320}`},
		{"error", "disk_full", ""},
		{"error", "capture_stalled", ""},
	}
	if got := crumbsOf(ev, "audio", "session", "player", "track", "settings", "error"); !slices.Equal(got, want) {
		t.Errorf("breadcrumbs\n got %q\nwant %q", got, want)
	}
	contexts, _ := ev["contexts"].(map[string]any)
	problem, _ := contexts["problem"].(map[string]any)
	if ev["message"] != "blocked: capture_stalled" || problem["detail"] != "No audio from the player for 10 s" || problem["capture.waited_s"] != "10" {
		t.Errorf("reported %v, problem %v", ev["message"], problem)
	}
	quiet(a, srv)
	if n := len(srv.Items("event")); n != 1 {
		t.Errorf("%d events, want the stall's alone", n)
	}
	if got, want := stepsOf(srv), []string{"first_audio", "first_saved", "ready"}; !slices.Equal(got, want) {
		t.Errorf("steps %q, want %q", got, want)
	}
	if got, want := metricsOf(srv), []string{
		`cut.offset distribution -480 {"by":"silence","kind":"boundary"}`,
		`track.kept counter 1 {"format":"mp3"}`,
		`track.kept counter 1 {}`,
		`track.saved counter 1 {"format":"flac"}`,
		`track.saved counter 1 {}`,
		`track.skipped counter 1 {"reason":"ad"}`,
	}; !slices.Equal(got, want) {
		t.Errorf("metrics\n got %q\nwant %q", got, want)
	}
	if got := transactions(srv, "track.finish"); len(got) != 1 {
		t.Errorf("%d saves timed, want 1", len(got))
	} else if tags, _ := got[0]["tags"].(map[string]any); tags["format"] != "flac" {
		t.Errorf("the save timed is %v", tags)
	}
}

// Of the recorder's errors, these alone are reported: not a full disk,
// a poor device, a low volume, a full counter, a silence or no media
// session, which are the user's to fix or are reported otherwise.
func TestTheRecorderErrorsWorthAReport(t *testing.T) {
	a, srv := trackerApp(t)
	reportable := []proto.ErrorCode{proto.ErrorCaptureStalled, proto.ErrorRingOverflow, proto.ErrorWrite, proto.ErrorTempFile,
		proto.ErrorOutputDir, proto.ErrorRead, proto.ErrorEncode, proto.ErrorRename, proto.ErrorNoTimeline}
	quietCodes := []proto.ErrorCode{proto.ErrorDiskFull, proto.ErrorCaptureSilent, proto.ErrorCaptureLowQuality, proto.ErrorPlayerVolumeLow,
		proto.ErrorCounterFull, proto.ErrorNoMediaSession, "some_new_code"}
	if got := slices.Sorted(maps.Keys(problemCodes)); !slices.Equal(got, slices.Sorted(slices.Values(reportable))) {
		t.Errorf("problemCodes %q", got)
	}
	// One report at a time. Two at once race in the test driver, which
	// takes their window's pictures at once, each on its reporting
	// goroutine, where a window takes them one after the other on the
	// toolkit's. They race too in the scrubbing of the breadcrumbs they
	// share (#1115).
	for _, code := range slices.Concat(quietCodes, reportable) {
		a.feedTracker(event(t, proto.EventError, proto.ErrorEvent{Code: code, Msg: "the message of " + string(code)}))
		a.reports.Wait()
	}
	srv.Wait(t, "event", len(reportable))
	quiet(a, srv)
	var got []string
	for _, it := range srv.Items("event") {
		got = append(got, it.JSON()["message"].(string))
	}
	sort.Strings(got)
	var want []string
	for _, code := range reportable {
		want = append(want, "blocked: "+string(code))
	}
	sort.Strings(want)
	if !slices.Equal(got, want) {
		t.Errorf("reported\n got %q\nwant %q", got, want)
	}
}

// With the bug tracker off, the tracker sends nothing and notes nothing,
// not even that it heard the first sound.
func TestTheTrackerIsQuietWhileOff(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, false)
	connect(t, a, m, false)
	a.feedTracker(event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -12}))
	a.feedTracker(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled}))
	a.reports.Wait()
	if a.heard {
		t.Error("the first sound was noted with the bug tracker off")
	}
	if n := quiet(a, srv); n != 0 {
		t.Errorf("%d requests with the bug tracker off", n)
	}
}

// A setting's value leaves when it cannot hold a name or a path: a bool or
// a number of the types JSON and Go give, or a string of 12 bytes at most
// with no slash, backslash, tilde, brace or space. Any other is "changed".
func TestSafeValueKeepsWhatHoldsNoNameOrPath(t *testing.T) {
	for _, c := range []struct {
		v, want any
	}{
		{true, true},
		{false, false},
		{3.5, 3.5},
		{float64(320), float64(320)},
		{7, 7},
		{int64(-7), int64(-7)},
		{int32(7), "changed"},
		{uint(7), "changed"},
		{float32(1.5), "changed"},
		{nil, "changed"},
		{"", ""},
		{"flac", "flac"},
		{"123456789012", "123456789012"},
		{"1234567890123", "changed"},
		{"artist/album", "changed"},
		{"a/b", "changed"},
		{`a\b`, "changed"},
		{"~", "changed"},
		{"{title}", "changed"},
		{"a b", "changed"},
		{", ", "changed"},
		{"D:Music", "D:Music"},
		{"über", "über"},
		{"éééééé", "éééééé"},
		{"ééééééé", "changed"},
		{"a\tb", "a\tb"},
		{[]any{"a"}, "changed"},
		{map[string]any{"a": 1}, "changed"},
	} {
		got := safeValue(c.v)
		if fmt.Sprintf("%T %v", got, got) != fmt.Sprintf("%T %v", c.want, c.want) {
			t.Errorf("safeValue(%#v) = %#v, want %#v", c.v, got, c.want)
		}
	}
}

// The checks that fail are those that fail, but advice and the player not
// running; the advice that fails is named apart, the player's included.
func TestTheChecksThatFailAndTheAdvice(t *testing.T) {
	checks := []proto.Check{
		{Name: "passes", OK: true},
		{Name: "fails", OK: false},
		{Name: "advice that fails", OK: false, Advice: true},
		{Name: "advice that passes", OK: true, Advice: true},
		{Name: "player not running", ID: proto.CheckPlayerRunning, OK: false},
		{Name: "player not running, advice", ID: proto.CheckPlayerRunning, OK: false, Advice: true},
		{Name: "fails too", ID: proto.CheckFFmpeg, OK: false},
	}
	if got, want := failingNames(checks), []string{"fails", "fails too"}; !slices.Equal(got, want) {
		t.Errorf("failing %q, want %q", got, want)
	}
	if got, want := adviceNames(checks), []string{"advice that fails", "player not running, advice"}; !slices.Equal(got, want) {
		t.Errorf("advice %q, want %q", got, want)
	}
	if failingNames(nil) != nil || adviceNames(nil) != nil {
		t.Error("names with no checks")
	}
}

// measureFinish times a save from its total before now, each step that
// took any time one after the other from the start, even past the end.
func TestMeasureFinishTimesEachStepOfASave(t *testing.T) {
	a, srv := trackerApp(t)
	cases := map[string]struct {
		t      proto.FinishTimings
		spans  []string
		length int64
	}{
		"all":  {proto.FinishTimings{TotalMs: 1000, TrimMs: 100, CoverMs: 50, EncodeMs: 700, TagMs: 50}, []string{"trim 0-100", "cover 100-150", "encode 150-850", "tags 850-900"}, 1000},
		"some": {proto.FinishTimings{TotalMs: 500, CoverMs: -5, EncodeMs: 400}, []string{"encode 0-400"}, 500},
		"none": {proto.FinishTimings{}, nil, 0},
		"over": {proto.FinishTimings{TotalMs: 100, EncodeMs: 300, TagMs: 20}, []string{"encode 0-300", "tags 300-320"}, 100},
	}
	for format, c := range cases {
		c.t.Format = format
		a.measureFinish(c.t)
	}
	a.tel.Flush(2 * time.Second)
	eventually(t, "the saves were not all timed", func() bool { return len(transactions(srv, "track.finish")) >= len(cases) })
	for _, tx := range transactions(srv, "track.finish") {
		tags, _ := tx["tags"].(map[string]any)
		format, _ := tags["format"].(string)
		c, ok := cases[format]
		if !ok {
			t.Errorf("a save timed with tags %v", tags)
			continue
		}
		if spans, length := spansOf(t, tx); !slices.Equal(spans, c.spans) || length != c.length {
			t.Errorf("%s: spans %q over %d ms, want %q over %d ms", format, spans, length, c.spans, c.length)
		}
	}
}

// What the user did leaves a breadcrumb; Record is a step, once; a tab
// shown, its name, none for an index out of the tabs.
func TestTheNotesOfWhatTheUserDid(t *testing.T) {
	a, srv := trackerApp(t)
	a.noteAction("rescan the library")
	a.noteAction("record")
	a.noteAction("record")
	a.noteTab(-1)
	a.noteTab(len(a.tabs.Items))
	a.noteTab(1)
	a.feedTracker(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled}))
	ui := crumbsOf(reported(t, a, srv).JSON(), "ui")
	want := []crumb{{"ui", "rescan the library", ""}, {"ui", "record", ""}, {"ui", "record", ""}, {"ui", "tab " + a.tabs.Items[1].Text, ""}}
	if len(ui) < len(want) || !slices.Equal(ui[len(ui)-len(want):], want) {
		t.Errorf("ui breadcrumbs %q, want them to end with %q", ui, want)
	}
	quiet(a, srv)
	if got, want := stepsOf(srv), []string{"first_record", "ready"}; !slices.Equal(got, want) {
		t.Errorf("steps %q, want %q", got, want)
	}
}

// A press of Keep anyway leaves a breadcrumb that says how it came, by the
// list's Space or a click, and its row: two takes were saved with no press
// the user knew of, and nothing said how (#1136).
func TestAKeepAnywayPressSaysHowItCameAndItsRow(t *testing.T) {
	a, srv := trackerApp(t)
	a.m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	for _, id := range []string{"s-1", "s-2"} {
		a.m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: "Neon Harbor", Title: "Midnight Ferry", LengthMs: 200000}}))
	}
	a.m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-1", Reason: proto.SkipIncomplete}))
	a.m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-2", Reason: proto.SkipDuplicate}))
	a.m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	keepable := func() {
		a.m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "s-1", Keepable: true}))
		a.render()
	}
	keepable()
	// The take cut short is the second row, under the duplicate: Down
	// reaches it, Right its first button, Keep anyway.
	c := a.win.Canvas()
	c.Focus(a.screens[tabRecord].(*recordScreen).list)
	pressKey(c, fyne.KeyDown)
	pressKey(c, fyne.KeyRight)
	pressSpace(c)
	// No recorder answers: the take is held again, and an error says so.
	// Fyne's test driver runs fyne.Do on the goroutine that calls it, not
	// on the window's: the test touches the window again only once the
	// call is done, or it draws alongside the error's dialog. The list
	// keeps the focus behind the dialog, and Keep anyway stays lit for the
	// click below.
	a.calls.Wait()
	keepable()
	_, keep := takeRow(t, a, "s-1")
	if keep == nil {
		t.Fatal("no Keep anyway on the take cut short")
	}
	test.Tap(keep)
	a.calls.Wait()
	a.feedTracker(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled}))
	var got []crumb
	for _, c := range crumbsOf(reported(t, a, srv).JSON(), "ui") {
		if c.message == "keep anyway" {
			got = append(got, c)
		}
	}
	want := []crumb{{"ui", "keep anyway", `{"by":"key","row":1}`}, {"ui", "keep anyway", `{"by":"pointer","row":1}`}}
	if !slices.Equal(got, want) {
		t.Errorf("Keep anyway breadcrumbs %q, want %q", got, want)
	}
}

// The launch report says the recorder got ready, how long it took, whether
// the app started it, the checks that fail and the advice, whether the
// window is drawn in software, and every check's facts; its timing has the
// recorder's start, when the app started it and it answered after, and
// the wait for its info, once it answered.
func TestTheLaunchReportOfEachWayToARecorder(t *testing.T) {
	const zero = -1
	for _, c := range []struct {
		name               string
		started, connected time.Duration // after the launch; zero for none
		software           bool
		spans              []string
		auto               string
	}{
		{name: "no start, no answer", started: zero, connected: zero, auto: "false"},
		{name: "answered", started: zero, connected: 2 * time.Second, spans: []string{"recorder.info 2000-end"}, auto: "false"},
		{name: "started, then answered", started: time.Second, connected: 3 * time.Second, software: true,
			spans: []string{"recorder.start 1000-3000", "recorder.info 3000-end"}, auto: "true"},
		{name: "answered before the start", started: 3 * time.Second, connected: time.Second, spans: []string{"recorder.info 1000-end"}, auto: "true"},
		{name: "answered as it started", started: 2 * time.Second, connected: 2 * time.Second, spans: []string{"recorder.info 2000-end"}, auto: "true"},
		{name: "started, no answer", started: time.Second, connected: zero, auto: "true"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := fakesentry.New(t)
			a, m := privacyApp(t, srv, true)
			// The bug tracker on, and no info yet: no launch report of its own.
			m.SetConn(model.Connected, "")
			values := defaults()
			values[trackerKey] = true
			m.SetSettings(values)
			a.render()
			if !a.tel.Enabled() {
				t.Fatal("the bug tracker is off")
			}
			launch := time.Now().Add(-time.Minute)
			a.launch = launchTrace{start: launch}
			if c.started != zero {
				a.launch.started = launch.Add(c.started)
			}
			if c.connected != zero {
				a.launch.connected = launch.Add(c.connected)
			}
			a.opts.SoftwareOpenGL = c.software
			s := a.last
			s.Info.Checks = []proto.Check{
				{ID: proto.CheckFFmpeg, Name: "ffmpeg found", Detail: "not on PATH"},
				{Name: "encoder", OK: false, Advice: true},
				{ID: proto.CheckOutputWritable, Name: "output folder writable", OK: true, Facts: map[string]string{"output.drive": "fixed"}},
				{ID: proto.CheckPlayerHeard, Name: "player heard", Facts: map[string]string{"silence.waited_s": "30"}},
			}
			a.launchReady(s)
			a.reports.Wait()
			a.tel.Flush(2 * time.Second)
			l := launchLog(t, srv)
			// auto_started, and every check's facts, the player heard check's
			// too, as PRIVACY.md lists them for each launch (#1111).
			for k, want := range map[string]string{
				"ready": "true", "auto_started": c.auto, "software_opengl": fmt.Sprint(c.software),
				"failing": `["ffmpeg found","player heard"]`, "advice": `["encoder"]`,
				"output.drive": "fixed", "silence.waited_s": "30",
			} {
				if l.Attrs[k] != want {
					t.Errorf("launch %s = %q, want %q", k, l.Attrs[k], want)
				}
			}
			if ms, err := time.ParseDuration(l.Attrs["ms"] + "ms"); err != nil || ms < time.Minute || ms > 2*time.Minute {
				t.Errorf("launch ms %q", l.Attrs["ms"])
			}
			var tx map[string]any
			eventually(t, "no launch timing", func() bool {
				if got := transactions(srv, "launch"); len(got) == 1 {
					tx = got[0]
					return true
				}
				return false
			})
			spans, length := spansOf(t, tx)
			for i, sp := range spans {
				spans[i] = strings.Replace(sp, fmt.Sprintf("-%d", length), "-end", 1)
			}
			if !slices.Equal(spans, c.spans) || length < time.Minute.Milliseconds() {
				t.Errorf("launch spans %q over %d ms, want %q", spans, length, c.spans)
			}
			if got := stepsOf(srv); !slices.Contains(got, "ready") {
				t.Errorf("steps %q", got)
			}
		})
	}
}
