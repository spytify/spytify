package ui

import (
	"errors"
	"path/filepath"
	"testing"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/telemetry"
	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/internal/ui/lang"
)

// closesOnEscapeEverywhere opens a modal, and Escape closes it from each of
// its controls in turn, then from nothing focused, as dismissed tells its
// Close, Cancel or No does.
func closesOnEscapeEverywhere(t *testing.T, a *App, name string, open func(), dismissed func() bool) {
	t.Helper()
	c := a.win.Canvas()
	open()
	first := c.Focused()
	if first == nil {
		t.Fatalf("%s opens with nothing focused", name)
	}
	stops := 1
	for ; stops < 50; stops++ {
		pressTab(c)
		if c.Focused() == first {
			break
		}
	}
	pressEscape(c)
	for stop := 0; stop <= stops; stop++ {
		open()
		if c.Overlays().Top() == nil {
			t.Fatalf("%s did not open", name)
		}
		at := "nothing focused"
		if stop < stops {
			for range stop {
				pressTab(c)
			}
			at = focusName(a, c.Focused())
		} else {
			c.Unfocus()
		}
		pressEscape(c)
		if c.Overlays().Top() != nil {
			t.Fatalf("Escape on %s left %s open", at, name)
		}
		if dismissed != nil && !dismissed() {
			t.Fatalf("Escape on %s closed %s otherwise than its Close, Cancel or No", at, name)
		}
	}
}

// Every modal closes on Escape, wherever the focus is in it: the dialogs,
// Fyne's included, the diagnostics and the crash reports.
func TestEscapeClosesEveryModal(t *testing.T) {
	t.Run("confirm and error", func(t *testing.T) {
		a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
		feedSession(t, m)
		a.render()
		quit := false
		a.quitApp = func() { quit = true }
		closesOnEscapeEverywhere(t, a, lang.QuitAsk, a.quit, func() bool { return !quit })
		closesOnEscapeEverywhere(t, a, lang.RestartRecorderAsk, a.player.restart, nil)
		closesOnEscapeEverywhere(t, a, "an error", func() { a.showError(errors.New("boom")) }, nil)
	})

	t.Run("diagnostics and sending them", func(t *testing.T) {
		srv := fakesentry.New(t)
		a, m := privacyApp(t, srv, true)
		connect(t, a, m, true)
		failCheck(a, m)
		l := a.screens[tabLogs].(*logsScreen)
		closesOnEscapeEverywhere(t, a, lang.Diagnostics, a.showDiagnostics, func() bool { return !l.open })
		answer := "none"
		closesOnEscapeEverywhere(t, a, lang.SendToDevelopers, func() {
			answer = "none"
			a.sendChecks(a.last, func(ok bool) { answer = "sent" })
		}, func() bool { return answer == "none" })
	})

	t.Run("first run and privacy", func(t *testing.T) {
		srv := fakesentry.New(t)
		a, _ := privacyApp(t, srv, true)
		prefs := a.fa.Preferences()
		closed := false
		closesOnEscapeEverywhere(t, a, lang.BeforeYouRecord, func() {
			closed = false
			prefs.SetBool(firstRunKey, false)
			a.maybeShowFirstRun(func() { closed = true })
		}, func() bool { return closed && prefs.Bool(firstRunKey) })
		closesOnEscapeEverywhere(t, a, lang.HelpFixIssues, func() {
			closed = false
			prefs.SetBool(privacySeenKey, false)
			a.askPrivacy(func() { closed = true })
		}, func() bool { return closed && prefs.Bool(privacySeenKey) })
	})

	t.Run("update", func(t *testing.T) {
		possible := updatePossible
		t.Cleanup(func() { updatePossible = possible })
		updatePossible = func() bool { return true }
		a, _ := connectedTestApp(t, defaults())
		a.offer, a.offerAsked = release{tag: "2.1.0", page: "https://x/2.1.0"}, true
		prefs := a.fa.Preferences()
		closesOnEscapeEverywhere(t, a, "the update question", func() {
			prefs.SetString(updateLaterKey, "")
			a.askUpdate()
		}, func() bool { return prefs.String(updateLaterKey) == "2.1.0" })
	})

	t.Run("crash", func(t *testing.T) {
		srv := fakesentry.New(t)
		a, m := privacyApp(t, srv, false)
		connect(t, a, m, false)
		a.tel = untracked(t, a.fa.Preferences())
		then := false
		closesOnEscapeEverywhere(t, a, "the crash report", func() {
			then = false
			a.showCrash(telemetry.Crash{Program: "spytifyd", Trace: "panic: boom"}, func() { then = true })
		}, func() bool { return then })
	})

	t.Run("VB-CABLE missing", func(t *testing.T) {
		missing := cableMissing
		t.Cleanup(func() { cableMissing = missing })
		cableMissing = func() bool { return true }
		_, _, s := settingsApp(t)
		closesOnEscapeEverywhere(t, s.app, lang.CableTitle, func() {
			s.sayCableMissing(settings.PlayerProtectOutput.String())
		}, nil)
	})
}

// The folder picker is Fyne's own, controls and all: Escape closes it with
// nothing focused, which is all of it the app reaches.
func TestEscapeClosesTheFolderPickerWithNothingFocused(t *testing.T) {
	a, _, _ := connectedApp(t)
	a.showTab(tabSettings)
	a.render()
	c := a.win.Canvas()
	tabTo(t, a, "Choose folder", 1)
	pressSpace(c)
	if c.Overlays().Top() == nil {
		t.Fatal("the folder picker did not open")
	}
	c.Unfocus()
	pressEscape(c)
	if c.Overlays().Top() != nil {
		t.Fatal("Escape left the folder picker open")
	}
}
