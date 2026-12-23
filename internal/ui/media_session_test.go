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
// player gets the kinds of setting to look for, never that player's. A
// session Windows lists with no app id names no setting at all (#965).
func TestTheMissingSessionAdviceFollowsThePlayer(t *testing.T) {
	def, other := model.NoMediaSessionText(true, false), model.NoMediaSessionText(false, false)
	if !strings.HasPrefix(def, lang.NoMediaSession) || !strings.HasSuffix(def, lang.NoMediaSessionDefault) {
		t.Errorf("default player: %q", def)
	}
	if !strings.HasPrefix(other, lang.NoMediaSession) || !strings.HasSuffix(other, lang.NoMediaSessionOther) || strings.Contains(other, "overlay") {
		t.Errorf("another player: %q", other)
	}
	for _, d := range []bool{true, false} {
		if got := model.NoMediaSessionText(d, true); got != lang.NoMediaSessionNoAppID {
			t.Errorf("no app id, default player %v: %q", d, got)
		}
	}
}

// A player that runs with no media session on Windows tells nothing of
// what it plays, so the session waits for a track forever. The Record tab
// says so, with the player's setting to turn on, and the warning goes once
// the recorder withdraws it (#960). A session with no app id is said as
// such (#965).
func TestAPlayerWithNoMediaSessionIsSaid(t *testing.T) {
	for _, c := range []struct {
		def, noAppID bool
		snap         string
	}{
		{true, false, "record-no-media-session"},
		{false, false, "record-no-media-session-other-player"},
		{true, true, "record-no-media-session-no-app-id"},
	} {
		a, m := connectedTestApp(t, defaults())
		m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
		e := proto.ErrorEvent{Code: proto.ErrorNoMediaSession, Msg: "the player runs but publishes no Windows media session, so nothing tells what it plays", Facts: map[string]string{"smtc.sessions": "Browser.App"}, DefaultPlayer: c.def, NoAppID: c.noAppID}
		want := model.NoMediaSessionText(c.def, c.noAppID)
		if got := model.WarningText(e, runtime.GOOS); got != want {
			t.Fatalf("%s: warning %q, want %q", c.snap, got, want)
		}
		m.Apply(event(t, proto.EventError, e))
		a.render()
		r := a.screens[tabRecord].(*recordScreen)
		if !r.alertRow.Visible() || r.alert.String() != want || r.alertDiagnose.Visible() || r.alertVolume.Visible() {
			t.Fatalf("%s: alert shown %v, text %q", c.snap, r.alertRow.Visible(), r.alert.String())
		}
		snapshot(t, a, c.snap)
		m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorNoMediaSession}))
		a.render()
		if r.alertRow.Visible() {
			t.Fatalf("%s: alert still shows %q with the session there", c.snap, r.alert.String())
		}
	}
}

// The media sessions check fails for a running player with no session of
// its own, and its detail says what to turn on; for a session with no app
// id, it says that (#965).
func TestTheMediaSessionsCheckSaysAMissingSession(t *testing.T) {
	for _, c := range []struct{ why, whose, snap string }{
		{"no_session", proto.DefaultPlayer, "logs-diagnostics-no-media-session"},
		{"no_session", "other_player", ""},
		{proto.NoAppID, proto.DefaultPlayer, "logs-diagnostics-no-media-session-no-app-id"},
	} {
		chk := proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", Detail: "the player runs but publishes no media session; sessions: Browser.App", Args: []string{c.why, c.whose, "Browser.App"}}
		want := model.NoMediaSessionText(c.whose == proto.DefaultPlayer, c.why == proto.NoAppID)
		if got := model.CheckDetail(chk, "windows"); got != want {
			t.Fatalf("%s %s: detail %q, want %q", c.why, c.whose, got, want)
		}
		a, m := connectedTestApp(t, defaults())
		m.SetInfo(windowsInfo(chk))
		a.showTab(tabLogs)
		a.render()
		tapButton(t, a.win.Content(), lang.Diagnostics)
		if d := texts(overlay(t, a)); !contains(d, lang.CheckMediaSessions) || !contains(d, want) {
			t.Errorf("%s %s: the diagnostics show %v", c.why, c.whose, d)
		}
		if c.snap != "" {
			snapshot(t, a, c.snap)
		}
	}
}

// Record this track from the start, with no media session to send it to,
// says what to turn on, not "Player interface not found"; with a session
// that has no app id, it says that (#965).
func TestRestartWithNoMediaSessionSaysWhy(t *testing.T) {
	for _, whose := range []string{proto.DefaultPlayer, "other_player", proto.NoAppID} {
		a, _, core := connectedApp(t)
		core.mu.Lock()
		core.noSession = whose
		core.mu.Unlock()
		test.Tap(a.screens[tabRecord].(*recordScreen).restart)
		// The call ends once its dialog is shown: the test driver runs
		// fyne.Do at once.
		a.calls.Wait()
		want := model.NoMediaSessionText(whose == proto.DefaultPlayer, whose == proto.NoAppID)
		if d := texts(overlay(t, a)); !contains(d, want) || contains(d, "Player interface not found") {
			t.Errorf("%s: the dialog shows %v", whose, d)
		}
	}
}
