package ui

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// feedWindowsSession is feedSession as on Windows: the tracks saved to
// the user's Music folder, the recorder's checks Windows' own.
func feedWindowsSession(t *testing.T, m *model.Model, saved ...string) {
	m.SetConn(model.Connected, "")
	m.SetInfo(windowsInfo(proto.Check{ID: proto.CheckOutputWritable, Name: "output folder writable", OK: true, Detail: `C:\Users\listener\Music\Spytify`}))
	m.SetSettings(defaults())
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	m.Apply(event(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 4242}))
	for i, title := range saved {
		id := fmt.Sprintf("s-%03d", i+1)
		m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: "M83", Title: title, Album: "Hurry Up, We're Dreaming", LengthMs: 134000 + int64(i)*20000, CoverURL: generatedCover(t, i+1)}}))
		m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
		m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: id, Path: `C:\Users\listener\Music\Spytify\M83\` + title + ".flac", DurationMs: 134000 + int64(i)*20000, Bytes: 18_200_000 + int64(i)*2_800_000, Tagged: true, TaggedBy: "lastfm"}))
	}
}

// part plays Midnight City's part n, mid-way after the first, until a
// pause ends it: its row goes to the list, held for Keep anyway, and the
// part before it is let go (#1087).
func part(t *testing.T, m *model.Model, n int) {
	id := fmt.Sprintf("s-%03d", n+2)
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: "M83", Title: "Midnight City", Album: "Hurry Up, We're Dreaming", LengthMs: 243000, CoverURL: generatedCover(t, 4), Midway: n > 1}}))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StatePaused}))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: id, Reason: proto.SkipIncomplete}))
	if n > 1 {
		m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: fmt.Sprintf("s-%03d", n+1)}))
	}
	m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: id, Keepable: true}))
}

// A track paused twice is three rows: the parts the next one replaced say
// they can no longer be kept, and only the last offers Keep anyway.
func TestRecordScreenListsEachPartOfAPausedTrack(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	feedWindowsSession(t, m, "Intro")
	for n := 1; n <= 3; n++ {
		part(t, m, n)
	}
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-006", Artist: "M83", Title: "Outro", Album: "Hurry Up, We're Dreaming", LengthMs: 247000, CoverURL: generatedCover(t, 5)}}))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	r.list.ScrollToTop()
	released := fmt.Sprintf(lang.SkippedFor, lang.ReasonIncomplete+lang.TooLateToKeep)
	var parts, let, keep int
	for _, row := range r.rows {
		if row.Title != "Midnight City" {
			continue
		}
		parts++
		if row.StatusText() == released {
			let++
		}
		if row.Keepable {
			keep++
		}
	}
	if all := texts(a.win.Content()); parts != 3 || let != 2 || keep != 1 || !contains(all, released) || !contains(all, lang.KeepAnyway) {
		t.Errorf("%d parts, %d let go, %d to keep: %v", parts, let, keep, all)
	}
	snapshot(t, a, "record-pause-parts")
}

// A part the player went on with mid-way says it is only a part while it
// records, and offers to record the track from the start; a take from
// the start offers nothing.
func TestRecordScreenOffersToRecordAPartFromTheStart(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	feedWindowsSession(t, m, "Intro", "Reunion")
	part(t, m, 1)
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-004", Artist: "M83", Title: "Midnight City", Album: "Hurry Up, We're Dreaming", LengthMs: 243000, CoverURL: generatedCover(t, 4), Midway: true}}))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if all := texts(a.win.Content()); !contains(all, lang.RecordingMidway) || !r.restart.Visible() {
		t.Errorf("a part recorded mid-way does not say so, or offers no restart: %v", all)
	}
	snapshot(t, a, "record-midway-part")

	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-005", Artist: "M83", Title: "Midnight City", Album: "Hurry Up, We're Dreaming", LengthMs: 243000, CoverURL: generatedCover(t, 4)}}))
	a.render()
	if all := texts(a.win.Content()); contains(all, lang.RecordingMidway) || r.restart.Visible() {
		t.Errorf("a take from the start says it is a part: %v", all)
	}
}
