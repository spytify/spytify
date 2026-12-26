package ui

import (
	"errors"
	"image"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/telemetry"
	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/link"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// privacyApp is a test app past its first-run notice, whose bug tracker,
// on or off, reports to a fake Sentry.
func privacyApp(t *testing.T, srv *fakesentry.Server, on bool) (*App, *model.Model) {
	t.Helper()
	fa := test.NewTempApp(t)
	fa.Preferences().SetBool(firstRunKey, true)
	fa.Preferences().SetBool(privacySeenKey, true)
	m := model.New()
	l := link.New(filepath.Join(t.TempDir(), "absent.sock"), m)
	tel := telemetry.New(telemetry.Options{DSN: srv.DSN(), Prefs: fa.Preferences(), TracesSampleRate: 1, ProblemSampleRate: 1})
	t.Cleanup(tel.Close)
	a := New(fa, l, m, Options{StateDir: t.TempDir(), ManualRender: true, NoUpdateCheck: true, AutoStart: true, Telemetry: tel,
		Privacy: map[string]any{trackerKey: on}})
	a.shown = true
	t.Cleanup(a.reports.Wait)
	return a, m
}

// untracked is the telemetry of a build without a bug tracker, whatever
// the shell exports: build.env's SPYTIFY_SENTRY_DSN gave the test one.
func untracked(t *testing.T, prefs fyne.Preferences) *telemetry.Client {
	t.Helper()
	t.Setenv("SPYTIFY_SENTRY_DSN", "")
	return telemetry.New(telemetry.Options{Prefs: prefs})
}

// connect gives the app a recorder with the bug tracker on or off.
func connect(t *testing.T, a *App, m *model.Model, on bool) {
	t.Helper()
	m.SetConn(model.Connected, "")
	m.SetInfo(info())
	values := defaults()
	values[trackerKey] = on
	m.SetSettings(values)
	a.render()
}

// failCheck makes ffmpeg's check fail.
func failCheck(a *App, m *model.Model) {
	in := info()
	in.Checks = append(in.Checks, proto.Check{ID: proto.CheckFFmpeg, Name: "ffmpeg found", Detail: "not on PATH"})
	m.SetInfo(in)
	a.render()
}

// quiet waits for anything queued, then says how many requests reached
// the server.
func quiet(a *App, srv *fakesentry.Server) int {
	a.tel.Flush(2 * time.Second)
	time.Sleep(200 * time.Millisecond)
	return srv.Requests()
}

// reported waits for the problem reports under way, then for the event
// that reached the server. The test driver runs fyne.Do at once, on the
// reporting goroutine, so pictureWait does not cut the window's picture
// short: under -race on a busy computer it alone outlasts srv.Wait.
func reported(t *testing.T, a *App, srv *fakesentry.Server) fakesentry.Item {
	t.Helper()
	a.reports.Wait()
	return srv.Wait(t, "event", 1)[0]
}

// With the bug tracker off, the app sends nothing at all, not at launch,
// not while recording, not on a problem, a failed start or a crash: the
// crash only shows, and the diagnostics say why their button is off.
func TestNothingLeavesWhenTheBugTrackerIsOff(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, false)
	leaveACrash(t, a, "boom")
	connect(t, a, m, false)
	a.checkCrashes()
	tapButton(t, overlay(t, a), lang.Close)
	a.launchFailed(errors.New(lang.RecorderNoAnswer))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -12}))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-1", Artist: "Neon Harbor", Title: "Midnight Ferry", LengthMs: 200000},
		Cut: &proto.TrackCut{Kind: "boundary", By: "silence", OffsetMs: -480}}))
	m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-1", Path: "/x.flac", Timings: &proto.FinishTimings{Format: "flac", EncodeMs: 900, TotalMs: 1000}}))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-2", Reason: proto.SkipIncomplete}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "No audio"}))
	a.showTab(tabLogs)
	failCheck(a, m)
	if a.win.Canvas().Overlays().Top() != nil {
		t.Error("a dialog shows with the bug tracker off")
	}
	diagnostics(t, a)
	if send := sendButton(t, a); !send.Disabled() || !contains(texts(overlay(t, a)), lang.TrackerOptedOut) {
		t.Errorf("Send to the developers: disabled %v, the dialog %v", send.Disabled(), texts(overlay(t, a)))
	}
	snapshot(t, a, "privacy-diagnostics-off")
	if n := quiet(a, srv); n != 0 {
		t.Fatalf("%d requests reached Sentry with the bug tracker off", n)
	}
	if left := telemetry.FindCrashes(a.opts.StateDir, a.fa.Preferences(), time.Now()); len(left) != 0 {
		t.Error("the crash would leave once the bug tracker is on")
	}
}

// The first-run notice shows the bug tracker ticked; nothing starts
// before it closes, and unticking it keeps it off.
func TestFirstRunShowsTheBugTrackerTicked(t *testing.T) {
	srv := fakesentry.New(t)
	a, _ := privacyApp(t, srv, true)
	a.shown = false
	a.fa.Preferences().SetBool(firstRunKey, false)
	a.fa.Preferences().SetBool(privacySeenKey, false)
	closed := false
	a.maybeShowFirstRun(func() {
		closed = true
		a.shown = true
		a.renderPrivacy(a.last)
	})
	d := overlay(t, a)
	snapshot(t, a, "privacy-first-run")
	box := checkBoxes(d, lang.TrackerSwitch)
	if len(box) != 1 || !box[0].Checked {
		t.Fatalf("the notice has %d bug tracker boxes, ticked %v", len(box), len(box) == 1 && box[0].Checked)
	}
	if a.tel.Enabled() {
		t.Fatal("the bug tracker started before the notice closed")
	}
	box[0].SetChecked(false)
	tapButton(t, d, lang.OK)
	if !closed || a.tel.Enabled() {
		t.Fatalf("closed %v, bug tracker on %v", closed, a.tel.Enabled())
	}
	if !a.fa.Preferences().Bool(privacySeenKey) {
		t.Error("the choice would be shown again")
	}
	if n := quiet(a, srv); n != 0 {
		t.Errorf("%d requests after opting out at first run", n)
	}
}

// firstLaunch is a test app at its first launch with its dialog open: the
// first-run notice or, firstRunSeen, the bug tracker's choice shown later
// to whoever saw that notice before it had one. Closing the dialog starts
// the app as ShowAndRun does, and sets *closed.
func firstLaunch(t *testing.T, srv *fakesentry.Server, firstRunSeen bool) (a *App, m *model.Model, closed *bool) {
	t.Helper()
	a, m = privacyApp(t, srv, true)
	a.shown = false
	a.fa.Preferences().SetBool(firstRunKey, firstRunSeen)
	a.fa.Preferences().SetBool(privacySeenKey, false)
	closed = new(bool)
	a.maybeShowFirstRun(func() {
		*closed = true
		a.shown = true
		a.renderPrivacy(a.last)
	})
	return a, m, closed
}

// Both first launch dialogs say what the bug tracker sends and link the
// privacy policy, PRIVACY.md as GitHub shows it. The link opens in the
// browser and leaves the dialog open. The dialog opens on the bug
// tracker's box, the link a Shift+Tab away.
func TestTheFirstLaunchLinksThePrivacyPolicy(t *testing.T) {
	if !strings.HasSuffix(privacyURL, "/blob/main/PRIVACY.md") {
		t.Fatalf("the policy is at %s", privacyURL)
	}
	if _, err := os.Stat(filepath.Join("..", "..", "PRIVACY.md")); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name         string
		firstRunSeen bool
		title        string
		snapshot     string
	}{
		{name: "first run", title: lang.BeforeYouRecord},
		{name: "later", firstRunSeen: true, title: lang.HelpFixIssues, snapshot: "privacy-later"},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := fakesentry.New(t)
			opened := fakeBrowser(t)
			a, _, closed := firstLaunch(t, srv, c.firstRunSeen)
			d := overlay(t, a)
			if c.snapshot != "" {
				snapshot(t, a, c.snapshot)
			}
			if all := texts(d); !contains(all, c.title) || !contains(all, lang.TrackerExplained) {
				t.Errorf("the dialog says %v", all)
			}
			var policy []*widget.Hyperlink
			for _, l := range visible[*widget.Hyperlink](d) {
				if l.Text == lang.PrivacyPolicy {
					policy = append(policy, l)
				}
			}
			if len(policy) != 1 {
				t.Fatalf("%d links to the privacy policy in %v", len(policy), texts(d))
			}
			// Space opens the link, as a tap on its text does: a Hyperlink
			// takes no tap on its padding.
			win := a.win.Canvas()
			if got := focusName(a, win.Focused()); got != lang.TrackerSwitch {
				t.Errorf("the dialog opens with %q focused", got)
			}
			pressShiftTab(win)
			pressSpace(win)
			text := policy[0].MinSize()
			test.TapAt(policy[0], fyne.NewPos(text.Width/2, text.Height/2))
			if len(*opened) != 2 || (*opened)[0] != privacyURL || (*opened)[1] != privacyURL {
				t.Errorf("Space and a tap opened %v, want %s twice", *opened, privacyURL)
			}
			if *closed || win.Overlays().Top() != d {
				t.Error("the link closed the dialog")
			}
		})
	}
}

// Nothing leaves before a first launch dialog closes, whatever happens
// meanwhile, such as a recorder that did not start or a capture that
// stalled: those are dropped, neither kept to send later nor counted as
// sent. Ticked, the bug tracker starts once the dialog closes, and the
// next stall leaves; unticked, it stays off and nothing leaves.
func TestNothingLeavesBeforeTheFirstLaunchIsAnswered(t *testing.T) {
	for _, c := range []struct {
		name         string
		firstRunSeen bool
		on           bool
	}{
		{name: "first run", on: true},
		{name: "first run, unticked"},
		{name: "later", firstRunSeen: true, on: true},
		{name: "later, unticked", firstRunSeen: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := fakesentry.New(t)
			a, m, closed := firstLaunch(t, srv, c.firstRunSeen)
			d := overlay(t, a)
			stall := func() {
				m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
				m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "No audio from the player for 10 s"}))
			}
			connect(t, a, m, true)
			a.launchFailed(errors.New(lang.RecorderNoAnswer))
			stall()
			if *closed || a.tel.Enabled() {
				t.Fatalf("with the dialog open: closed %v, bug tracker on %v", *closed, a.tel.Enabled())
			}
			if n := quiet(a, srv); n != 0 {
				t.Fatalf("%d requests reached Sentry before the dialog closed", n)
			}
			box := checkBoxes(d, lang.TrackerSwitch)
			if len(box) != 1 || !box[0].Checked {
				t.Fatalf("%d bug tracker boxes, ticked %v", len(box), len(box) == 1 && box[0].Checked)
			}
			box[0].SetChecked(c.on)
			tapButton(t, d, lang.OK)
			if seen := a.fa.Preferences().Bool(privacySeenKey); !*closed || a.tel.Enabled() != c.on || !seen {
				t.Fatalf("closed %v, bug tracker on %v, choice seen %v", *closed, a.tel.Enabled(), seen)
			}
			stall()
			if !c.on {
				if n := quiet(a, srv); n != 0 {
					t.Errorf("%d requests with the bug tracker unticked", n)
				}
				return
			}
			if ev := reported(t, a, srv).JSON(); ev["message"] != "blocked: capture_stalled" {
				t.Errorf("the stall after the dialog left as %v", ev["message"])
			}
		})
	}
}

// The bug tracker follows the setting; on, the recorder's problems leave
// with the steps and clicks that led there, a full disk excepted.
func TestTheBugTrackerFollowsTheSetting(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, false)
	connect(t, a, m, false)
	if a.tel.Enabled() {
		t.Fatal("the bug tracker is on with the setting off")
	}
	a.showTab(tabSettings)
	a.render()
	set := a.screens[tabSettings].(*settingsScreen)
	set.search.SetText("privacy")
	if all := texts(set.root); !contains(all, lang.TrackerSwitch) {
		t.Errorf("the Privacy section shows %v", all)
	}
	snapshot(t, a, "privacy-settings")
	set.search.SetText("")
	m.Apply(event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{trackerKey: true}}))
	a.render()
	if !a.tel.Enabled() {
		t.Fatal("the bug tracker is off with the setting on")
	}
	a.showTab(tabLogs)
	failCheck(a, m)
	tapButton(t, diagnostics(t, a), lang.RunChecksAgain)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: "only 10 MB free"}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "No audio from the player for 10 s"}))
	ev := reported(t, a, srv).JSON()
	if ev["message"] != "blocked: capture_stalled" {
		t.Errorf("problem %v", ev["message"])
	}
	crumbs, _ := ev["breadcrumbs"].([]any)
	var trail []string
	for _, c := range crumbs {
		trail = append(trail, c.(map[string]any)["message"].(string))
	}
	if all := strings.Join(trail, " | "); !strings.Contains(all, "run the checks again") || !strings.Contains(all, "recording") {
		t.Errorf("breadcrumbs %v", trail)
	}
	m.Apply(event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{trackerKey: false}}))
	a.render()
	if a.tel.Enabled() {
		t.Fatal("the bug tracker is still on")
	}
}

// A problem report waits for the window's picture, up to 2 s. The
// recorder's events keep reaching the model meanwhile: the report is made
// off the link's goroutine.
func TestAProblemReportHoldsNoRecorderEvent(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, false)
	connect(t, a, m, false)
	m.Apply(event(t, proto.EventSettingsChanged, proto.SettingsValues{Values: map[string]any{trackerKey: true}}))
	a.render()
	if !a.tel.Enabled() {
		t.Fatal("the bug tracker is off with the setting on")
	}
	picture := make(chan struct{})
	var once sync.Once
	release := func() { once.Do(func() { close(picture) }) }
	defer release()
	a.tel.SetScreenshot(func() image.Image {
		<-picture
		return nil
	})
	done := make(chan struct{})
	go func() {
		m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureStalled, Msg: "No audio from the player for 10 s"}))
		m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		release()
		t.Fatal("the next event waited for the problem's picture")
	}
	if m.Snapshot().Session != proto.StateRecording {
		t.Fatalf("session %v after the event", m.Snapshot().Session)
	}
	release()
	if ev := srv.Wait(t, "event", 1)[0].JSON(); ev["message"] != "blocked: capture_stalled" {
		t.Errorf("problem %v", ev["message"])
	}
}
