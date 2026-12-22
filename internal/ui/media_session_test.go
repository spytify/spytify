package ui

import (
	"runtime"
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// A player that runs with no media session on Windows tells nothing of
// what it plays, so the session waits for a track forever. The Record tab
// says so, with the player's setting to turn on, and the warning goes once
// the recorder withdraws it (#960).
func TestAPlayerWithNoMediaSessionIsSaid(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	e := proto.ErrorEvent{Code: proto.ErrorNoMediaSession, Msg: "the player runs but publishes no Windows media session, so nothing tells what it plays", Facts: map[string]string{"smtc.sessions": "Browser.App"}}
	if got := model.WarningText(e, runtime.GOOS); got != lang.NoMediaSession {
		t.Fatalf("warning %q, want %q", got, lang.NoMediaSession)
	}
	m.Apply(event(t, proto.EventError, e))
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if !r.alertRow.Visible() || r.alert.String() != lang.NoMediaSession || r.alertDiagnose.Visible() || r.alertVolume.Visible() {
		t.Fatalf("alert shown %v, text %q", r.alertRow.Visible(), r.alert.String())
	}
	snapshot(t, a, "record-no-media-session")
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorNoMediaSession}))
	a.render()
	if r.alertRow.Visible() {
		t.Fatalf("alert still shows %q with the session there", r.alert.String())
	}
}

// The media sessions check fails for a running player with no session of
// its own, and its detail says which setting to turn on.
func TestTheMediaSessionsCheckSaysAMissingSession(t *testing.T) {
	c := proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", Detail: "the player runs but publishes no media session; sessions: Browser.App", Args: []string{"no_session", "Browser.App"}}
	if got := model.CheckDetail(c, "windows"); got != lang.NoMediaSession {
		t.Fatalf("detail %q, want %q", got, lang.NoMediaSession)
	}
	a, m := connectedTestApp(t, defaults())
	m.SetInfo(windowsInfo(c))
	a.showTab(tabLogs)
	a.render()
	tapButton(t, a.win.Content(), lang.Diagnostics)
	if d := texts(overlay(t, a)); !contains(d, lang.CheckMediaSessions) || !contains(d, lang.NoMediaSession) {
		t.Errorf("the diagnostics show %v", d)
	}
	snapshot(t, a, "logs-diagnostics-no-media-session")
}

// Record this track from the start, with no media session to send it to,
// says which setting to turn on, not "Player interface not found".
func TestRestartWithNoMediaSessionSaysWhy(t *testing.T) {
	a, _, core := connectedApp(t)
	core.mu.Lock()
	core.noSession = true
	core.mu.Unlock()
	test.Tap(a.screens[tabRecord].(*recordScreen).restart)
	// The call ends once its dialog is shown: the test driver runs
	// fyne.Do at once.
	a.calls.Wait()
	if d := texts(overlay(t, a)); !contains(d, lang.NoMediaSession) || contains(d, "Player interface not found") {
		t.Errorf("the dialog shows %v", d)
	}
}
