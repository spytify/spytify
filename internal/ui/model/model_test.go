package model

import (
	"encoding/json"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/pkg/proto"
)

func ev(t *testing.T, method string, payload any) proto.Event {
	t.Helper()
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	return proto.Event{Method: method, Params: raw}
}

// Every reason the recorder can give for a skip has its words in the
// lexicon, so a row never shows the protocol's value ("duplicate", "ad").
func TestEachSkipReasonHasItsText(t *testing.T) {
	f, err := parser.ParseFile(token.NewFileSet(), filepath.Join("..", "..", "..", "pkg", "proto", "proto.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var reasons []proto.SkipReason
	for _, d := range f.Decls {
		g, ok := d.(*ast.GenDecl)
		if !ok || g.Tok != token.CONST {
			continue
		}
		for _, spec := range g.Specs {
			v := spec.(*ast.ValueSpec)
			if typ, ok := v.Type.(*ast.Ident); !ok || typ.Name != "SkipReason" {
				continue
			}
			for _, value := range v.Values {
				s, err := strconv.Unquote(value.(*ast.BasicLit).Value)
				if err != nil {
					t.Fatal(err)
				}
				reasons = append(reasons, proto.SkipReason(s))
			}
		}
	}
	if len(reasons) < 8 {
		t.Fatalf("found %d skip reasons in package proto: %v", len(reasons), reasons)
	}
	lexicon := map[string]bool{lang.ReasonDuplicate: true, lang.ReasonTooShort: true, lang.ReasonAd: true,
		lang.ReasonIncomplete: true, lang.ReasonSeeked: true, lang.ReasonLowQuality: true, lang.ReasonSilent: true, lang.ReasonStopped: true}
	for _, r := range reasons {
		if got := ReasonText(r); !lexicon[got] {
			t.Errorf("a track skipped as %q shows %q, not a text of the lexicon", r, got)
		}
	}
}

func started(t *testing.T, id, title string) proto.Event {
	return ev(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: "Artist", Title: title, Album: "Album", LengthMs: 180000}})
}

func TestSessionList(t *testing.T) {
	m := New()
	clock := time.Date(2026, 10, 23, 12, 0, 0, 0, time.UTC)
	m.now = func() time.Time { return clock }
	changes := 0
	m.OnChange(func() { changes++ })

	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	m.Apply(started(t, "s-001", "One"))
	s := m.Snapshot()
	if !s.Recording() || s.Current == nil || s.Current.Title != "One" || s.Current.Status != Recording {
		t.Fatalf("after start: %+v", s)
	}

	m.Apply(started(t, "s-002", "Two"))
	s = m.Snapshot()
	if s.Current.Title != "Two" || len(s.Rows) != 1 || s.Rows[0].Status != Saving {
		t.Fatalf("after second start: current %+v rows %+v", s.Current, s.Rows)
	}

	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-001", Path: "/m/One.flac", DurationMs: 179000, Bytes: 20e6, Tagged: true, TaggedBy: "lastfm"}))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-002", Reason: proto.SkipAd}))
	s = m.Snapshot()
	if s.Rows[0].Status != Saved || s.Rows[0].Path != "/m/One.flac" {
		t.Fatalf("finished row: %+v", s.Rows[0])
	}
	if got := s.Rows[0].StatusText(); got != lang.Saved {
		t.Fatalf("a track tagged online shows %q, want Saved", got)
	}
	if s.Current == nil || s.Current.StatusText() != fmt.Sprintf(lang.SkippedFor, lang.ReasonAd) {
		t.Fatalf("a skipped current track stays current: %+v", s.Current)
	}

	// The skipped item ends and the core waits: the card empties.
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	if s = m.Snapshot(); s.Current != nil || s.Rows[0].Title != "Two" {
		t.Fatalf("waiting kept the skipped card: %+v", s.Current)
	}

	m.Apply(started(t, "s-003", "Three"))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-003", Path: "/m/Three.flac", Bytes: 1e6, Tagged: true, TaggedBy: "local"}))
	s = m.Snapshot()
	if s.Current != nil {
		t.Fatalf("a finished current track leaves the card: %+v", s.Current)
	}
	if got := []string{s.Rows[0].Title, s.Rows[1].Title, s.Rows[2].Title}; got[0] != "Three" || got[1] != "Two" || got[2] != "One" {
		t.Fatalf("rows not newest first: %v", got)
	}
	if s.Rows[0].Status != Saved {
		t.Fatalf("locally tagged file shows %q, want Saved", s.Rows[0].Status)
	}
	if tot := s.Totals(); tot.Saved != 2 || tot.Skipped != 1 || tot.Ads != 1 || tot.Bytes != 21e6 {
		t.Fatalf("totals %+v", tot)
	}

	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	if s = m.Snapshot(); s.Recording() || len(s.Rows) != 3 {
		t.Fatalf("idle keeps the list: %+v", s)
	}
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	if s = m.Snapshot(); len(s.Rows) != 0 {
		t.Fatalf("a new session starts a new list: %d rows", len(s.Rows))
	}
	if changes == 0 {
		t.Fatal("listeners not called")
	}
}

func TestReplayRebuildsTheSessionForALateClient(t *testing.T) {
	m := New()
	m.Replay([]proto.Event{
		ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}),
		started(t, "a", "First"),
		started(t, "b", "Second"),
		ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipTooShort}),
		ev(t, proto.EventLog, proto.LogEvent{Level: "info", Msg: "replayed logs are ignored"}),
	})
	s := m.Snapshot()
	if s.Current == nil || s.Current.Title != "Second" || len(s.Rows) != 1 || s.Rows[0].StatusText() != fmt.Sprintf(lang.SkippedFor, lang.ReasonTooShort) {
		t.Fatalf("state %+v", s)
	}
	if len(s.Logs) != 0 {
		t.Fatal("replay added log lines that log.tail already returned")
	}
}

// A take cut short offers Keep anyway until it is let go; kept, it is saving
// until its file reads "Saved: partial".
func TestKeepableTakes(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipIncomplete}))
	m.Apply(started(t, "b", "Second"))
	m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a", Keepable: true}))
	if s := m.Snapshot(); len(s.Rows) != 1 || !s.Rows[0].Keepable {
		t.Fatalf("rows %+v", s.Rows)
	}

	m.Keeping("a", true)
	if r := m.Snapshot().Rows[0]; r.Keepable || r.Status != Saving {
		t.Fatalf("keeping %+v", r)
	}
	m.Keeping("a", false)
	if r := m.Snapshot().Rows[0]; r.Status != Skipped || r.StatusText() != fmt.Sprintf(lang.SkippedFor, lang.ReasonIncomplete) {
		t.Fatalf("not kept %+v", r)
	}

	m.Keeping("a", true)
	m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a"}))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "a", Path: "/m/First (partial).flac", Partial: true}))
	if r := m.Snapshot().Rows[0]; r.Keepable || r.StatusText() != fmt.Sprintf(lang.SavedWith, "partial") {
		t.Fatalf("kept %+v", r)
	}

	// Let go: the button goes, the row stays skipped and says it can no
	// longer be kept.
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "b", Reason: proto.SkipSeeked}))
	m.Apply(started(t, "c", "Third"))
	m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "b", Keepable: true}))
	m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "b"}))
	for _, r := range m.Snapshot().Rows {
		if r.ID == "b" && (r.Keepable || r.StatusText() != fmt.Sprintf(lang.SkippedFor, lang.ReasonSeeked+lang.TooLateToKeep)) {
			t.Fatalf("let go %+v", r)
		}
	}
}

// A take recorder.auto_save_partial saves goes from skipped to "Saved:
// partial" with no Keep anyway: the recorder never offers it.
func TestAnAutoSavedTakeReadsSavedPartial(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipSeeked}))
	m.Apply(started(t, "b", "Second"))
	if r := m.Snapshot().Rows[0]; r.Keepable || r.StatusText() != fmt.Sprintf(lang.SkippedFor, lang.ReasonSeeked) {
		t.Fatalf("before its file %+v", r)
	}
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "a", Path: "/m/First (partial).flac", Partial: true}))
	if r := m.Snapshot().Rows[0]; r.Keepable || r.Status != Saved || r.StatusText() != fmt.Sprintf(lang.SavedWith, "partial") {
		t.Fatalf("saved %+v", r)
	}
}

// A take in low quality says so, offers Keep anyway like a take cut short,
// and once kept reads "Saved: low quality", not partial.
func TestALowQualityTakeSaysSo(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(started(t, "b", "Second"))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipLowQuality}))
	m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a", Keepable: true}))
	if r := m.Snapshot().Rows[0]; !r.Keepable || r.StatusText() != fmt.Sprintf(lang.SkippedFor, lang.ReasonLowQuality) {
		t.Fatalf("skipped %+v, %q", r, r.StatusText())
	}
	m.Keeping("a", true)
	m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a"}))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "a", Path: "/m/First (low quality).flac", Partial: true}))
	if r := m.Snapshot().Rows[0]; r.StatusText() != fmt.Sprintf(lang.SavedWith, "low quality") {
		t.Fatalf("kept %+v, %q", r, r.StatusText())
	}
}

// A take saved while the player's own volume was under 100% reads "Saved:
// low volume".
func TestALowVolumeSaysSo(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(started(t, "b", "Second"))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "a", Path: "/m/First (low volume).flac", LowVolume: true}))
	if r := m.Snapshot().Rows[0]; r.Status != Saved || r.StatusText() != fmt.Sprintf(lang.SavedWith, "low volume") {
		t.Errorf("saved %+v, %q", r, r.StatusText())
	}
}

// A take kept partial names its other marks too, where it said "Saved:
// partial" alone, and a take the player went silent in reads muted.
func TestASavedTakeNamesEveryMark(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(started(t, "b", "Second"))
	m.Apply(started(t, "c", "Third"))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "a", Path: "/m/First (muted).flac", Muted: true}))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "b", Path: "/m/Second (partial) (muted).flac", Partial: true, Muted: true}))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "c", Path: "/m/Third (partial) (low volume) (muted).flac", Partial: true, LowVolume: true, Muted: true}))
	rows := m.Snapshot().Rows
	for i, want := range []string{"partial, low volume, muted", "partial, muted", "muted"} {
		if r := rows[i]; r.StatusText() != fmt.Sprintf(lang.SavedWith, want) {
			t.Errorf("row %d: %q, want Saved: %s", i, r.StatusText(), want)
		}
	}
}

// A track skipped as already recorded has the file the recorder names, or,
// played again while this session's take of it was being saved, that
// take's file once it is there.
func TestASkippedTrackHasItsFile(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipDuplicate, Path: "/m/First.flac"}))
	// b is saved before c, the same track, is skipped.
	m.Apply(started(t, "b", "Second"))
	m.Apply(started(t, "c", "Second"))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "b", Path: "/m/Second.flac"}))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "c", Reason: proto.SkipDuplicate, Of: "b"}))
	// e, the same track as d, is skipped while d is being saved.
	m.Apply(started(t, "d", "Third"))
	m.Apply(started(t, "e", "Third"))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "e", Reason: proto.SkipDuplicate, Of: "d"}))
	paths := func() map[string]string {
		s := m.Snapshot()
		got := map[string]string{s.Current.ID: s.Current.Path}
		for _, r := range s.Rows {
			got[r.ID] = r.Path
		}
		return got
	}
	if got := paths(); got["e"] != "" {
		t.Fatalf("e has %q before d is saved", got["e"])
	}
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "d", Path: "/m/Third.flac"}))
	want := map[string]string{"a": "/m/First.flac", "b": "/m/Second.flac", "c": "/m/Second.flac", "d": "/m/Third.flac", "e": "/m/Third.flac"}
	if got := paths(); !maps.Equal(got, want) {
		t.Errorf("paths %v, want %v", got, want)
	}
}

// Sizes counts what Snapshot would copy, and the rows cleared.
func TestSizes(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	for _, id := range []string{"a", "b", "c"} {
		m.Apply(started(t, id, "Track "+id))
	}
	m.Apply(ev(t, proto.EventLog, proto.LogEvent{Level: "info", Msg: "line"}))
	s := m.Snapshot()
	if rows, logs, cleared := m.Sizes(); rows != len(s.Rows) || rows == 0 || logs != 1 || cleared != 0 {
		t.Fatalf("sizes %d %d %d, snapshot has %d rows", rows, logs, cleared, len(s.Rows))
	}
	m.ClearRows()
	if rows, _, cleared := m.Sizes(); rows != 0 || cleared != len(s.Rows) {
		t.Fatalf("after ClearRows: %d rows, %d cleared", rows, cleared)
	}
}

func TestSettingsLogsAndErrors(t *testing.T) {
	m := New()
	m.SetSettings(map[string]any{"encode.format": "mp3", "output.dir": "/m"})
	m.Apply(ev(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{"encode.format": "flac"}}))
	s := m.Snapshot()
	if s.Settings["encode.format"] != "flac" || s.Settings["output.dir"] != "/m" {
		t.Fatalf("settings %v", s.Settings)
	}
	s.Settings["encode.format"] = "changed by the caller"
	if m.Snapshot().Settings["encode.format"] != "flac" {
		t.Fatal("Snapshot shares the settings map")
	}
	for i := 0; i < maxLogs+10; i++ {
		m.Apply(ev(t, proto.EventLog, proto.LogEvent{Level: "info", Msg: "line"}))
	}
	if n := len(m.Snapshot().Logs); n != maxLogs {
		t.Fatalf("%d log lines kept", n)
	}
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: "only 10 MB free"}))
	if e := m.Snapshot().LastError; e == nil || e.Code != proto.ErrorDiskFull {
		t.Fatalf("last error %+v", e)
	}
	m.Apply(ev(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 42}))
	if s := m.Snapshot(); !s.TargetKnown || !s.Target.Running || s.Target.PID != 42 {
		t.Fatalf("target %+v", s.Target)
	}
}

func TestStatusSnapshotForALateClient(t *testing.T) {
	m := New()
	m.SetStatus(proto.SessionStatusResult{State: proto.StateRecording, SessionID: "x", Track: &proto.Track{ID: "x-004", Title: "Now"}})
	s := m.Snapshot()
	if s.Current == nil || s.Current.ID != "x-004" || s.SessionID != "x" {
		t.Fatalf("state %+v", s)
	}
}

func TestElapsedIsCappedAtLength(t *testing.T) {
	m := New()
	start := time.Now()
	m.now = func() time.Time { return start.Add(10 * time.Minute) }
	if got := m.Elapsed(Row{Started: start, LengthMs: 180000}); got != 3*time.Minute {
		t.Fatalf("elapsed %v", got)
	}
}

func state(t *testing.T, st proto.SessionState) proto.Event {
	return ev(t, proto.EventSessionState, proto.SessionStateEvent{State: st})
}

// Paused at 0:59 for 20 s, the track showed 1:19 once resumed while the
// player was at 1:00: the core cuts the pause out of the take.
func TestElapsedLeavesPausesOut(t *testing.T) {
	m := New()
	clock := time.Date(2026, 11, 1, 13, 37, 48, 0, time.UTC)
	m.now = func() time.Time { return clock }
	elapsed := func() time.Duration { c, _, _ := m.Live(); return m.Elapsed(*c) }

	m.Apply(state(t, proto.StateRecording))
	m.Apply(started(t, "s-001", "One"))
	clock = clock.Add(59 * time.Second)
	m.Apply(state(t, proto.StatePaused))
	clock = clock.Add(20 * time.Second)
	if got := elapsed(); got != 59*time.Second {
		t.Fatalf("paused for 20 s: %v, want 59s", got)
	}
	m.Apply(state(t, proto.StateRecording))
	clock = clock.Add(time.Second)
	if got := elapsed(); got != time.Minute {
		t.Fatalf("a second after resuming: %v, want 1m0s", got)
	}
	m.Apply(state(t, proto.StatePaused))
	clock = clock.Add(2 * time.Minute)
	m.Apply(state(t, proto.StateRecording))
	clock = clock.Add(10 * time.Second)
	if got := elapsed(); got != 70*time.Second {
		t.Fatalf("after a second pause: %v, want 1m10s", got)
	}
}

func TestElapsedOfATrackStartedWhilePaused(t *testing.T) {
	m := New()
	clock := time.Date(2026, 11, 1, 13, 37, 48, 0, time.UTC)
	m.now = func() time.Time { return clock }
	elapsed := func() time.Duration { c, _, _ := m.Live(); return m.Elapsed(*c) }

	m.Apply(state(t, proto.StateRecording))
	m.Apply(state(t, proto.StatePaused))
	m.Apply(started(t, "s-001", "One"))
	clock = clock.Add(30 * time.Second)
	if got := elapsed(); got != 0 {
		t.Fatalf("started while paused: %v, want 0s", got)
	}
	m.Apply(state(t, proto.StateRecording))
	clock = clock.Add(5 * time.Second)
	if got := elapsed(); got != 5*time.Second {
		t.Fatalf("after resuming: %v, want 5s", got)
	}

	// A client that connects during a pause starts the clock stopped too.
	late := New()
	late.now = m.now
	late.SetStatus(proto.SessionStatusResult{State: proto.StatePaused, SessionID: "x", Track: &proto.Track{ID: "x-004", Title: "Now"}})
	clock = clock.Add(time.Minute)
	if c, _, _ := late.Live(); late.Elapsed(*c) != 0 {
		t.Fatalf("snapshot while paused: %v, want 0s", late.Elapsed(*c))
	}
}

func TestSortRows(t *testing.T) {
	now := time.Now()
	rows := []Row{{Title: "b", Artist: "Z", Started: now}, {Title: "a", Artist: "Y", Started: now.Add(time.Minute)}}
	if got := SortRows(rows, "date"); got[0].Title != "a" {
		t.Fatalf("date: %v", got)
	}
	if got := SortRows(rows, "artist"); got[0].Artist != "Y" {
		t.Fatalf("artist: %v", got)
	}
	if rows[0].Title != "b" {
		t.Fatal("SortRows changed its input")
	}
}

func TestClearRowsSurvivesAReplay(t *testing.T) {
	m := New()
	events := []proto.Event{
		ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}),
		started(t, "s-001", "One"),
		ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-001", Path: "/m/One.flac"}),
		started(t, "s-002", "Two"),
	}
	m.Replay(events)
	m.ClearRows()
	s := m.Snapshot()
	if len(s.Rows) != 0 || s.Current == nil || s.Current.Title != "Two" {
		t.Fatalf("after clear: rows %+v current %+v", s.Rows, s.Current)
	}
	// A reconnect replays the same events: the cleared row stays gone.
	m.Replay(events)
	if s = m.Snapshot(); len(s.Rows) != 0 {
		t.Fatalf("replay brought back %+v", s.Rows)
	}
	m.Apply(started(t, "s-003", "Three"))
	if s = m.Snapshot(); len(s.Rows) != 1 || s.Rows[0].Title != "Two" {
		t.Fatalf("a later track: rows %+v", s.Rows)
	}
}

func TestAudioBackClearsTheNoAudioWarning(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "no audio"}))
	m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{}))
	if e := m.Snapshot().LastError; e != nil {
		t.Fatalf("warning kept after audio came back: %+v", e)
	}
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: "only 10 MB free"}))
	m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{}))
	if e := m.Snapshot().LastError; e == nil || e.Code != proto.ErrorDiskFull {
		t.Fatalf("other errors must stay: %+v", e)
	}
}

// The warning of a capture too poor to record from holds while audio
// flows, and goes when the core withdraws it: the same code, no message.
func TestAGoodCaptureAgainClearsTheLowQualityWarning(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Msg: "16 kHz mono"}))
	m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{}))
	if e := m.Snapshot().LastError; e == nil || e.Code != proto.ErrorCaptureLowQuality {
		t.Fatalf("warning %+v", e)
	}
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality}))
	if e := m.Snapshot().LastError; e != nil {
		t.Fatalf("warning kept with the capture fit again: %+v", e)
	}
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: "only 10 MB free"}))
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality}))
	if e := m.Snapshot().LastError; e == nil || e.Code != proto.ErrorDiskFull || e.Msg != "only 10 MB free" {
		t.Fatalf("other errors must stay: %+v", e)
	}
}

// The warning of a capture that hears only silence holds while silent
// levels flow, unlike the one of no audio at all, and goes when the core
// withdraws it.
func TestSoundAgainClearsTheSilenceWarning(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureSilent, Msg: "only silence"}))
	m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -120, RMSDBFS: -120}))
	if e := m.Snapshot().LastError; e == nil || e.Code != proto.ErrorCaptureSilent {
		t.Fatalf("warning %+v", e)
	}
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureSilent}))
	if e := m.Snapshot().LastError; e != nil {
		t.Fatalf("warning kept with sound again: %+v", e)
	}
}

func TestTrackStartedKeepsTheSourceFormat(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-001", Title: "A"}, Source: &proto.AudioSource{SampleRate: 44100, Channels: 2}}))
	if c := m.Snapshot().Current; c == nil || c.SourceRate != 44100 || c.SourceChannels != 2 {
		t.Fatalf("current %+v", c)
	}
}

// QA found the app taking a whole core while recording: every 10 Hz level
// event ran a full redraw. Level events reach only the level listeners.
func TestLevelEventsDoNotRedrawTheWindow(t *testing.T) {
	m := New()
	var full, level int
	m.OnChange(func() { full++ })
	m.OnLevel(func() { level++ })
	m.Apply(started(t, "s-001", "A"))
	full = 0
	for i := 0; i < 50; i++ {
		m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{RMSDBFS: -20}))
	}
	if full != 0 || level != 50 {
		t.Fatalf("50 level events ran %d full redraws and %d level updates", full, level)
	}
}

// Each level report replaces the last whole: one without channels, from a
// recorder that does not tell them apart, keeps none of the last one's.
func TestALevelReportReplacesTheLast(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{RMSDBFS: -14, Channels: []proto.ChannelLevel{{RMSDBFS: -13}, {RMSDBFS: -16}}}))
	m.Apply(ev(t, proto.EventLevel, proto.LevelEvent{RMSDBFS: -6}))
	if _, _, l := m.Live(); l.RMSDBFS != -6 || len(l.Channels) != 0 {
		t.Fatalf("level %+v, want -6 dBFS and no channels", l)
	}
}

// Snapshots share the log lines instead of copying them, and the lines a
// snapshot holds never change: the model adds lines after its last one
// and drops old ones from the front, and a line a reader appends goes to a
// copy of its own.
func TestSnapshotsShareLogLinesThatNeverChange(t *testing.T) {
	m := New()
	for i := range 10 {
		m.Apply(ev(t, proto.EventLog, proto.LogEvent{Level: "info", Msg: fmt.Sprintf("line %d", i)}))
	}
	a, b := m.Snapshot(), m.Snapshot()
	if &a.Logs[0] != &b.Logs[0] {
		t.Fatal("two snapshots copied the log lines")
	}
	_ = append(a.Logs, proto.LogEvent{Msg: "a reader's"})
	for i := range 2 * maxLogs {
		m.Apply(ev(t, proto.EventLog, proto.LogEvent{Level: "info", Msg: fmt.Sprintf("later %d", i)}))
	}
	for i, l := range a.Logs {
		if want := fmt.Sprintf("line %d", i); l.Msg != want {
			t.Fatalf("snapshot line %d became %q, want %q", i, l.Msg, want)
		}
	}
	if s := m.Snapshot(); len(s.Logs) != maxLogs || s.Logs[len(s.Logs)-1].Msg != fmt.Sprintf("later %d", 2*maxLogs-1) {
		t.Fatalf("the model holds %d lines, the last %q", len(s.Logs), s.Logs[len(s.Logs)-1].Msg)
	}
}

// A session with no timeline is reported to the bug tracker only: it
// shows no warning, and takes none away.
func TestANoTimelineReportIsNoWarning(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorNoTimeline, Msg: "the player's media session had no timeline for 2 reads"}))
	if e := m.Snapshot().LastError; e != nil {
		t.Fatalf("warning %+v", e)
	}
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: "only 10 MB free"}))
	m.Apply(ev(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorNoTimeline, Msg: "the player's media session had no timeline for 2 reads"}))
	if e := m.Snapshot().LastError; e == nil || e.Code != proto.ErrorDiskFull {
		t.Fatalf("warning %+v, want the full disk's kept", e)
	}
}

// A pause ends the take (#1087): its row goes to the list as soon as it
// is skipped, and the track goes on in a part that started mid-way. The
// part before it, held until then, is let go and says so; the last part
// alone offers Keep anyway.
func TestEachPartOfAPausedTrackIsARow(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a1", "Stop and Go"))
	for i, id := range []string{"a1", "a2", "a3"} {
		m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StatePaused}))
		m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: id, Reason: proto.SkipIncomplete}))
		if s := m.Snapshot(); s.Current != nil {
			t.Fatalf("part %d stays current once paused: %+v", i+1, s.Current)
		}
		if i > 0 {
			m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a" + strconv.Itoa(i)}))
		}
		m.Apply(ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: id, Keepable: true}))
		if i < 2 {
			m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
			m.Apply(ev(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "a" + strconv.Itoa(i+2), Artist: "Artist", Title: "Stop and Go", Album: "Album", LengthMs: 180000, Midway: true}}))
			if c := m.Snapshot().Current; c == nil || !c.Midway {
				t.Fatalf("part %d is not said mid-way: %+v", i+2, c)
			}
		}
	}
	rows := m.Snapshot().Rows
	if len(rows) != 3 {
		t.Fatalf("rows %+v, want the three parts", rows)
	}
	released := fmt.Sprintf(lang.SkippedFor, lang.ReasonIncomplete+lang.TooLateToKeep)
	for _, r := range rows {
		i, _ := strconv.Atoi(r.ID[1:])
		i--
		last := r.ID == "a3"
		if r.Keepable != last || (r.StatusText() == released) == last || r.Midway != (i > 0) {
			t.Errorf("part %d: keepable %v, %q, mid-way %v", i+1, r.Keepable, r.StatusText(), r.Midway)
		}
	}
}

// A take the recorder can no longer save while it still plays, as on a
// full disk, stays the current track: only a pause or a move ends a take.
func TestATakeSkippedWhileItRecordsStaysCurrent(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "a", "First"))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipIncomplete}))
	if c := m.Snapshot().Current; c == nil || c.ID != "a" {
		t.Fatalf("current %+v, want the take still playing", c)
	}
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipSeeked}))
	if s := m.Snapshot(); s.Current != nil || len(s.Rows) != 1 {
		t.Fatalf("a take moved along its track bar stays current: %+v", s.Current)
	}
}

// The status of a session started on a part says it is one.
func TestStatusSaysATakeIsAPart(t *testing.T) {
	m := New()
	m.SetStatus(proto.SessionStatusResult{State: proto.StateRecording, Track: &proto.Track{ID: "a2", Title: "Stop and Go", Midway: true}})
	if c := m.Snapshot().Current; c == nil || !c.Midway {
		t.Fatalf("current %+v", c)
	}
}
