package ui

import (
	"context"
	"errors"
	"testing"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// The question about a newer release waits for the end of a session, comes
// once, and stays away after Later while the button stays.
func TestAnUpdateIsOfferedOnceNothingRecords(t *testing.T) {
	possible, run := updatePossible, updateRun
	t.Cleanup(func() { updatePossible, updateRun = possible, run })
	updatePossible = func() bool { return true }
	a, m := connectedTestApp(t, defaults())
	top := func() bool { return a.win.Canvas().Overlays().Top() != nil }

	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	a.render()
	a.offer = release{tag: "9.0.0", page: "https://x/9"}
	a.render()
	if top() {
		t.Fatal("asked during a session")
	}
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	a.render()
	if !top() {
		t.Fatal("not asked once the session ended")
	}
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateLater)
	a.render()
	if top() || a.fa.Preferences().String(updateLaterKey) != "9.0.0" {
		t.Error("asked again after Later")
	}

	// From the button: refused while a session runs, then done.
	quits := 0
	a.quitApp = func() { quits++ }
	ran := make(chan string, 2)
	updateRun = func(_ context.Context, tag, _ string, _ func() error) error { ran <- tag; return nil }
	a.askUpdate()
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateNow)
	if tag := <-ran; tag != "9.0.0" {
		t.Errorf("updated to %q", tag)
	}
	a.calls.Wait()
	if quits != 1 {
		t.Errorf("the app quit %d times, want 1", quits)
	}
}

// A copy that cannot update itself leads to the page, and a failed update
// leaves the app open.
func TestAnUpdateByHandOpensThePage(t *testing.T) {
	possible, run, open := updatePossible, updateRun, openLink
	t.Cleanup(func() { updatePossible, updateRun, openLink = possible, run, open })
	var opened string
	openLink = func(l string) error { opened = l; return nil }
	a, _ := connectedTestApp(t, defaults())
	a.offer, a.offerAsked = release{tag: "9.0.0", page: "https://x/9"}, true
	updatePossible = func() bool { return false }
	a.askUpdate()
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateDownload)
	if opened != "https://x/9" {
		t.Errorf("opened %q", opened)
	}

	updatePossible = func() bool { return true }
	updateRun = func(context.Context, string, string, func() error) error { return errors.New("no network") }
	a.quitApp = func() { t.Error("the app quit though the update failed") }
	a.askUpdate()
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateNow)
	a.calls.Wait()
	if a.updating || a.win.Canvas().Overlays().Top() == nil {
		t.Error("the failure is not told")
	}
}

func TestTheRecorderIsNotClosedWhileItRecords(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	if err := a.closeRecorder(); err == nil || err.Error() != lang.UpdateBusy {
		t.Errorf("got %v", err)
	}
	m.SetConn(model.Disconnected, "")
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	if err := a.closeRecorder(); err != nil {
		t.Errorf("no recorder to close: %v", err)
	}
}
