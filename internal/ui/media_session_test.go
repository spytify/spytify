package ui

import (
	"runtime"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// The player builds record by default publishes a media session only with
// its overlay setting on: the window names that setting for it. Any other
// player gets the kinds of setting to look for, never that player's.
func TestTheMissingSessionAdviceFollowsThePlayer(t *testing.T) {
	def, other := model.NoMediaSessionText(true), model.NoMediaSessionText(false)
	if !strings.HasPrefix(def, lang.NoMediaSession) || !strings.HasSuffix(def, lang.NoMediaSessionDefault) {
		t.Errorf("default player: %q", def)
	}
	if !strings.HasPrefix(other, lang.NoMediaSession) || !strings.HasSuffix(other, lang.NoMediaSessionOther) || strings.Contains(other, "overlay") {
		t.Errorf("another player: %q", other)
	}
}

// A player that runs with no media session on Windows tells nothing of
// what it plays, so the session waits for a track forever. The Record tab
// says so, with the player's setting to turn on, and the warning goes once
// the recorder withdraws it (#960).
func TestAPlayerWithNoMediaSessionIsSaid(t *testing.T) {
	for _, def := range []bool{true, false} {
		a, m := connectedTestApp(t, defaults())
		m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
		e := proto.ErrorEvent{Code: proto.ErrorNoMediaSession, Msg: "the player runs but publishes no Windows media session, so nothing tells what it plays", Facts: map[string]string{"smtc.sessions": "Browser.App"}, DefaultPlayer: def}
		want := model.NoMediaSessionText(def)
		if got := model.WarningText(e, runtime.GOOS); got != want {
			t.Fatalf("default player %v: warning %q, want %q", def, got, want)
		}
		m.Apply(event(t, proto.EventError, e))
		a.render()
		r := a.screens[tabRecord].(*recordScreen)
		if !r.alertRow.Visible() || r.alert.String() != want || r.alertDiagnose.Visible() || r.alertVolume.Visible() {
			t.Fatalf("default player %v: alert shown %v, text %q", def, r.alertRow.Visible(), r.alert.String())
		}
		if def {
			snapshot(t, a, "record-no-media-session")
		} else {
			snapshot(t, a, "record-no-media-session-other-player")
		}
		m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorNoMediaSession}))
		a.render()
		if r.alertRow.Visible() {
			t.Fatalf("alert still shows %q with the session there", r.alert.String())
		}
	}
}

// The media sessions check fails for a running player with no session of
// its own, and its detail says what to turn on.
func TestTheMediaSessionsCheckSaysAMissingSession(t *testing.T) {
	for _, whose := range []string{proto.DefaultPlayer, "other_player"} {
		c := proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", Detail: "the player runs but publishes no media session; sessions: Browser.App", Args: []string{"no_session", whose, "Browser.App"}}
		want := model.NoMediaSessionText(whose == proto.DefaultPlayer)
		if got := model.CheckDetail(c, "windows"); got != want {
			t.Fatalf("%s: detail %q, want %q", whose, got, want)
		}
		a, m := connectedTestApp(t, defaults())
		m.SetInfo(windowsInfo(c))
		a.showTab(tabLogs)
		a.render()
		tapButton(t, a.win.Content(), lang.Diagnostics)
		if d := texts(overlay(t, a)); !contains(d, lang.CheckMediaSessions) || !contains(d, want) {
			t.Errorf("%s: the diagnostics show %v", whose, d)
		}
		if whose == proto.DefaultPlayer {
			snapshot(t, a, "logs-diagnostics-no-media-session")
		}
	}
}

// Record this track from the start, with no media session to send it to,
// says what to turn on, not "Player interface not found".
func TestRestartWithNoMediaSessionSaysWhy(t *testing.T) {
	for _, whose := range []string{proto.DefaultPlayer, "other_player"} {
		a, _, core := connectedApp(t)
		core.mu.Lock()
		core.noSession = whose
		core.mu.Unlock()
		test.Tap(a.screens[tabRecord].(*recordScreen).restart)
		// The call ends once its dialog is shown: the test driver runs
		// fyne.Do at once.
		a.calls.Wait()
		want := model.NoMediaSessionText(whose == proto.DefaultPlayer)
		if d := texts(overlay(t, a)); !contains(d, want) || contains(d, "Player interface not found") {
			t.Errorf("%s: the dialog shows %v", whose, d)
		}
	}
}
