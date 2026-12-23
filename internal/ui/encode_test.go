package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// longTake feeds the session, then a 58-min take that ended while the
// next track records: it is on its way to its file.
func longTake(t *testing.T, m *model.Model) {
	t.Helper()
	feedSession(t, m)
	m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-004", Path: "/Users/listener/Music/Spytify/M83/Midnight City.flac", DurationMs: 243000, Bytes: 31_400_000, Tagged: true}))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-005", Artist: "Ensemble Nord", Title: "The Long Night", Album: "Long Nights", LengthMs: 58*60000 + 12000, CoverURL: generatedCover(t, 3)}}))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-006", Artist: "M83", Title: "Raconte-moi une histoire", Album: "Hurry Up, We're Dreaming", LengthMs: 190000, CoverURL: generatedCover(t, 5)}}))
}

func encodingEvent(t *testing.T, id string, phase proto.EncodePhase, percent, eta, stalled int) proto.Event {
	t.Helper()
	e := proto.TrackEncodingEvent{ID: id, Phase: phase, Percent: percent, StalledS: stalled}
	if eta >= 0 {
		e.EtaS = &eta
	}
	return event(t, proto.EventTrackEncoding, e)
}

// takeRow is the drawn row of take id: its badge and its Keep anyway or
// Stop button, shown or not.
func takeRow(t *testing.T, a *App, id string) (*badge, *rowButton) {
	t.Helper()
	r := a.screens[tabRecord].(*recordScreen)
	i := slices.IndexFunc(r.items, func(it sessionItem) bool { return it.kind == itemTrack && it.row.ID == id })
	if i < 0 {
		t.Fatalf("no row for %s", id)
	}
	r.list.ScrollTo(i)
	cr := rowAt(r.list, i)
	if cr == nil {
		t.Fatalf("row %d of %s is not drawn", i, id)
	}
	right := cr.content.(*fyne.Container).Objects[0].(*fyne.Container).Objects[2].(*fyne.Container)
	b := right.Objects[0].(*fyne.Container).Objects[0].(*badge)
	keep := right.Objects[1].(*fyne.Container)
	if !keep.Visible() {
		return b, nil
	}
	return b, keep.Objects[0].(*rowButton)
}

// A take on its way to its file says in its badge how far it is, grey,
// with Stop where Keep anyway goes; the badge is amber, counting down,
// once ffmpeg stops moving; a take stopped reads Not saved. Each state is
// pictured, in both themes for the encode.
func TestARowFollowsItsEncode(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	longTake(t, m)
	for _, c := range []struct {
		name    string
		ev      proto.Event
		text    string
		stop    bool
		fill    fyne.ThemeColorName
		picture bool
	}{
		{"waiting", encodingEvent(t, "s-005", proto.PhaseWaiting, 0, -1, 0), "Waiting to encode", true, theme.ColorNameInputBackground, true},
		{"loudness", encodingEvent(t, "s-005", proto.PhaseLoudness, 40, 20, 0), "Measuring loudness · 40%", true, theme.ColorNameInputBackground, true},
		{"encoding", encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0), "Encoding · 29% · 1 min left", true, theme.ColorNameInputBackground, true},
		{"stuck", encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 15), "Encoder stuck · stops in 45 s", true, colorSkippedBadge, true},
		{"moving again", encodingEvent(t, "s-005", proto.PhaseEncode, 30, 70, 0), "Encoding · 30% · 1 min left", true, theme.ColorNameInputBackground, false},
		{"stopped", event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-005", Reason: proto.SkipEncodeStopped}), "Not saved: encoding stopped", false, colorSkippedBadge, true},
	} {
		m.Apply(c.ev)
		a.render()
		b, btn := takeRow(t, a, "s-005")
		if b.text != c.text || b.fill != c.fill {
			t.Errorf("%s: badge %q in %s, want %q in %s", c.name, b.text, b.fill, c.text, c.fill)
		}
		switch {
		case c.stop && (btn == nil || btn.Text != lang.Stop || btn.Icon != theme.MediaStopIcon()):
			t.Errorf("%s: no Stop on the row: %+v", c.name, btn)
		case !c.stop && btn != nil:
			t.Errorf("%s: %q on the row", c.name, btn.Text)
		}
		if c.picture {
			snapshot(t, a, "record-encode-"+c.name)
		}
	}
}

// Both themes draw the encode with the colors they have.
func TestTheEncodeInBothThemes(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	longTake(t, m)
	m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0))
	for _, look := range []string{"light", "dark"} {
		values := defaults()
		values["app.theme"] = look
		m.SetSettings(values)
		a.render()
		if b, btn := takeRow(t, a, "s-005"); b.text != "Encoding · 29% · 1 min left" || btn == nil {
			t.Fatalf("%s: badge %q, button %v", look, b.text, btn)
		}
		snapshot(t, a, "record-encode-"+look)
	}
}

// The session ends with its capture: Record is back while its last take
// goes on encoding in the list.
func TestRecordIsBackWhileTheLastTakeEncodes(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	longTake(t, m)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	m.Apply(encodingEvent(t, "s-006", proto.PhaseWaiting, 0, -1, 0))
	m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 64, 30, 0))
	a.render()
	if a.action.Text != lang.Record || a.action.Disabled() {
		t.Errorf("the app bar offers %q, disabled %v", a.action.Text, a.action.Disabled())
	}
	all := texts(a.win.Content())
	for _, want := range []string{lang.SessionEnded, "Encoding · 64% · 30 s left", "Waiting to encode"} {
		if !contains(all, want) {
			t.Errorf("no %q in %q", want, all)
		}
	}
	snapshot(t, a, "record-session-ended-encoding")
}

// Stop on a row stops that take's encode.
func TestStopOnARowStopsItsEncode(t *testing.T) {
	a, m, core := connectedApp(t)
	longTake(t, m)
	m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0))
	a.render()
	_, btn := takeRow(t, a, "s-005")
	if btn == nil {
		t.Fatal("no Stop on the row")
	}
	test.Tap(btn)
	waitCall(t, core, proto.MethodTrackStopEncode)
	core.mu.Lock()
	defer core.mu.Unlock()
	if !slices.Equal(core.stopEncodes, []string{"s-005"}) {
		t.Fatalf("track.stop_encode for %v", core.stopEncodes)
	}
}

// Quitting while a take is encoded, the session over or not, asks: Cancel,
// Stop it and quit, which loses it, or Quit once saved, the default, the
// window closing at once and the recorder going once the file is there.
func TestQuittingWhileATakeEncodesAsks(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	longTake(t, m)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0))
	a.render()
	quits := 0
	a.quitApp = func() { quits++ }

	a.quit()
	d := overlay(t, a)
	want := fmt.Sprintf(lang.EncodingOne, "The Long Night", "29%, about 1 min left")
	if all := texts(d); !contains(all, lang.QuitAsk) || !contains(all, want) {
		t.Fatalf("the dialog says %q, want %q", all, want)
	}
	for _, b := range []string{lang.Cancel, lang.StopItAndQuit, lang.QuitOnceSaved} {
		if len(buttons(d, b)) != 1 {
			t.Errorf("no %q button", b)
		}
	}
	snapshot(t, a, "quit-while-encoding")
	tapButton(t, d, lang.Cancel)
	if quits != 0 || a.win.Canvas().Overlays().Top() != nil {
		t.Fatalf("Cancel: %d quits, dialog left %v", quits, a.win.Canvas().Overlays().Top() != nil)
	}

	a.quit()
	tapButton(t, overlay(t, a), lang.QuitOnceSaved)
	if quits != 1 || a.stopEncodes {
		t.Fatalf("Quit once saved: %d quits, stop encodes %v", quits, a.stopEncodes)
	}

	a.quit()
	tapButton(t, overlay(t, a), lang.StopItAndQuit)
	if quits != 2 || !a.stopEncodes {
		t.Fatalf("Stop it and quit: %d quits, stop encodes %v", quits, a.stopEncodes)
	}
}

// With two takes on their way, and a session recording, the dialog says
// both: the track being recorded is not kept, and the two are lost if
// stopped.
func TestQuittingWhileRecordingAndEncodingSaysBoth(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	longTake(t, m)
	m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-007", Artist: "M83", Title: "Outro", LengthMs: 247000}}))
	m.Apply(encodingEvent(t, "s-006", proto.PhaseWaiting, 0, -1, 0))
	a.render()
	a.quitApp = func() {}
	a.quit()
	d := overlay(t, a)
	want := lang.QuitText + " " + fmt.Sprintf(lang.EncodingMany, 2)
	if all := texts(d); !contains(all, want) || len(buttons(d, lang.StopThemAndQuit)) != 1 {
		t.Fatalf("the dialog says %q, want %q and %q", all, want, lang.StopThemAndQuit)
	}
}

// Escape answers the dialog as Cancel does.
func TestEscapeCancelsQuittingWhileEncoding(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	longTake(t, m)
	m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0))
	a.render()
	quits := 0
	a.quitApp = func() { quits++ }
	a.quit()
	overlay(t, a)
	escape(a.win.Canvas())
	if quits != 0 || a.win.Canvas().Overlays().Top() != nil {
		t.Fatalf("Escape: %d quits, dialog left %v", quits, a.win.Canvas().Overlays().Top() != nil)
	}
}

// The recorder goes as the app quits: once its takes are saved, or at once
// with them stopped. A login service stays, and only stops those takes.
func TestQuittingTellsTheRecorderWhetherToStopItsEncodes(t *testing.T) {
	for _, c := range []struct {
		service, stop bool
		shutdowns     []proto.CoreShutdownParams
		stopped       []string
	}{
		{false, false, []proto.CoreShutdownParams{{}}, nil},
		{false, true, []proto.CoreShutdownParams{{StopEncodes: true}}, nil},
		{true, false, nil, nil},
		{true, true, nil, []string{"s-005"}},
	} {
		t.Run(fmt.Sprintf("service=%v,stop=%v", c.service, c.stop), func(t *testing.T) {
			old := daemonIsService
			daemonIsService = func() bool { return c.service }
			t.Cleanup(func() { daemonIsService = old })
			a, m, core := connectedApp(t)
			longTake(t, m)
			m.Apply(encodingEvent(t, "s-005", proto.PhaseEncode, 29, 75, 0))
			a.render()
			a.stopEncodes = c.stop
			a.stopDaemon()
			core.mu.Lock()
			defer core.mu.Unlock()
			if !slices.Equal(core.shutdowns, c.shutdowns) || !slices.Equal(core.stopEncodes, c.stopped) {
				t.Fatalf("core.shutdown %v, track.stop_encode %v", core.shutdowns, core.stopEncodes)
			}
		})
	}
}
