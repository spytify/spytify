package model

import (
	"slices"
	"testing"

	"github.com/spytify/spytify/pkg/proto"
)

func encoding(t *testing.T, id string, phase proto.EncodePhase, percent, eta, stalled int) proto.Event {
	e := proto.TrackEncodingEvent{ID: id, Phase: phase, Percent: percent, StalledS: stalled}
	if eta >= 0 {
		e.EtaS = &eta
	}
	return ev(t, proto.EventTrackEncoding, e)
}

func row(t *testing.T, m *Model, id string) Row {
	t.Helper()
	s := m.Snapshot()
	for _, r := range s.Rows {
		if r.ID == id {
			return r
		}
	}
	t.Fatalf("no row %s in %+v", id, s.Rows)
	return Row{}
}

// A take on its way to its file says, in its chip, where it is: waiting
// behind another, the loudness pass, the encode with the time left once
// known, and ffmpeg stuck, counting down to the recorder stopping it at
// 60 s. It can be stopped until its file is there.
func TestATakeOnItsWaySaysHowFarItIs(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "s-001", "The Long Night"))
	if r := m.Snapshot().Current; r.Stoppable() {
		t.Fatal("the track being recorded can be stopped as an encode")
	}
	m.Apply(started(t, "s-002", "Next"))
	if r := row(t, m, "s-001"); r.StatusText() != "Saving" || r.Stoppable() {
		t.Fatalf("before the recorder said anything: %q, stoppable %v", r.StatusText(), r.Stoppable())
	}
	for _, c := range []struct {
		ev    proto.Event
		text  string
		stuck bool
	}{
		{encoding(t, "s-001", proto.PhaseWaiting, 0, -1, 0), "Waiting to encode", false},
		{encoding(t, "s-001", proto.PhaseLoudness, 40, 20, 0), "Measuring loudness · 40%", false},
		{encoding(t, "s-001", proto.PhaseEncode, 0, -1, 0), "Encoding · 0%", false},
		{encoding(t, "s-001", proto.PhaseEncode, 29, 75, 0), "Encoding · 29% · 1 min left", false},
		{encoding(t, "s-001", proto.PhaseEncode, 64, 30, 0), "Encoding · 64% · 30 s left", false},
		{encoding(t, "s-001", proto.PhaseEncode, 64, 30, 9), "Encoding · 64% · 30 s left", false},
		{encoding(t, "s-001", proto.PhaseEncode, 64, 30, 15), "Encoder stuck · stops in 45 s", true},
		{encoding(t, "s-001", proto.PhaseLoudness, 12, -1, 58), "Encoder stuck · stops in 2 s", true},
		{encoding(t, "s-001", proto.PhaseEncode, 65, 29, 0), "Encoding · 65% · 29 s left", false},
	} {
		m.Apply(c.ev)
		r := row(t, m, "s-001")
		if r.StatusText() != c.text || r.Stuck() != c.stuck || !r.Stoppable() {
			t.Errorf("%s: %q stuck %v stoppable %v, want %q stuck %v", c.ev.Params, r.StatusText(), r.Stuck(), r.Stoppable(), c.text, c.stuck)
		}
	}
	if got := row(t, m, "s-001").HowFar(); got != "65%, about 29 s left" {
		t.Errorf("how far for Quit: %q", got)
	}
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-001", Path: "/music/The Long Night.mp3"}))
	if r := row(t, m, "s-001"); r.StatusText() != "Saved" || r.Stoppable() || r.Stuck() {
		t.Fatalf("once saved: %q, stoppable %v", r.StatusText(), r.Stoppable())
	}
}

// The recorder may say a take waits before the next track starts: the
// take ended, and its row leaves the card.
func TestATakeTheRecorderHandsOnLeavesTheCard(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "s-001", "One"))
	m.Apply(encoding(t, "s-001", proto.PhaseWaiting, 0, -1, 0))
	s := m.Snapshot()
	if s.Current != nil || len(s.Rows) != 1 || s.Rows[0].StatusText() != "Waiting to encode" {
		t.Fatalf("current %+v rows %+v", s.Current, s.Rows)
	}
}

// A take whose encode was stopped is not saved, and counts as skipped.
func TestAStoppedEncodeIsNotSaved(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "s-001", "The Long Night"))
	m.Apply(started(t, "s-002", "Next"))
	m.Apply(encoding(t, "s-001", proto.PhaseEncode, 21, 25, 0))
	m.Apply(ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-001", Reason: proto.SkipEncodeStopped}))
	r := row(t, m, "s-001")
	if r.StatusText() != "Not saved: encoding stopped" || r.Stoppable() {
		t.Fatalf("%q, stoppable %v", r.StatusText(), r.Stoppable())
	}
	if tot := m.Snapshot().Totals(); tot.Skipped != 1 || tot.Saved != 0 {
		t.Fatalf("totals %+v", tot)
	}
}

// The session ends with its capture, its last takes still on their way:
// a session started meanwhile lists them, until they are saved, with its
// own tracks; the rest of the last list goes.
func TestTheTakesStillOnTheirWayStayInTheNextSession(t *testing.T) {
	m := New()
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(started(t, "s-001", "Saved One"))
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-001", Path: "/music/Saved One.mp3"}))
	m.Apply(started(t, "s-002", "The Long Night"))
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	m.Apply(encoding(t, "s-002", proto.PhaseEncode, 10, 300, 0))
	m.Apply(ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	m.Apply(started(t, "t-001", "New One"))
	s := m.Snapshot()
	var ids []string
	for _, r := range s.Rows {
		ids = append(ids, r.ID)
	}
	if !slices.Equal(ids, []string{"s-002"}) || s.Current == nil || s.Current.ID != "t-001" {
		t.Fatalf("rows %v, current %+v", ids, s.Current)
	}
	m.Apply(ev(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-002", Path: "/music/The Long Night.mp3"}))
	if r := row(t, m, "s-002"); r.Status != Saved {
		t.Fatalf("the take saved in the next session: %+v", r)
	}
}

// Under a minute a row counts seconds, then whole minutes.
func TestTimeLeft(t *testing.T) {
	for s, want := range map[int]string{0: "1 s", 1: "1 s", 45: "45 s", 59: "59 s", 60: "1 min", 89: "1 min", 90: "2 min", 3600: "60 min"} {
		if got := TimeLeft(s); got != want {
			t.Errorf("TimeLeft(%d) = %q, want %q", s, got, want)
		}
	}
}
