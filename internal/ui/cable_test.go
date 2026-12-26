package ui

import (
	"testing"

	"fyne.io/fyne/v2/test"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/pkg/proto"
)

// Turning on the setting that records through VB-CABLE says when Windows
// shows none, with a link to VB-Audio's site, and only then.
func TestTheVirtualOutputSaysItsCableIsMissing(t *testing.T) {
	missing := cableMissing
	t.Cleanup(func() { cableMissing = missing })
	_, _, s := settingsApp(t)
	key := settings.PlayerProtectOutput.String()

	cableMissing = func() bool { return false }
	if s.sayCableMissing(key) {
		t.Error("said with the cable there")
	}
	cableMissing = func() bool { return true }
	if s.sayCableMissing(settings.PlayerMuteOutput.String()) {
		t.Error("said for a setting that needs no cable")
	}
	open := openLink
	t.Cleanup(func() { openLink = open })
	var opened string
	openLink = func(l string) error { opened = l; return nil }
	if !s.sayCableMissing(key) {
		t.Fatal("not said with the cable missing")
	}
	top := s.app.win.Canvas().Overlays().Top()
	links := visible[*hyperlink](top)
	if len(links) != 1 {
		t.Fatalf("%d links in the note, want VB-Audio's site", len(links))
	}
	snapshot(t, s.app, "cable")
	links[0].OnTapped()
	if opened != "https://vb-cable.com" {
		t.Errorf("the link opened %q", opened)
	}
	tapButton(t, top, lang.OK)
	if s.app.win.Canvas().Overlays().Top() != nil {
		t.Error("the note stayed after OK")
	}
}

// The switch turns the setting on, cable or not: Spytify installs nothing,
// and the recorder records as before until the cable is there.
func TestTheVirtualOutputGoesOnWithoutItsCable(t *testing.T) {
	missing := cableMissing
	t.Cleanup(func() { cableMissing = missing })
	cableMissing = func() bool { return true }
	a, _, core := connectedApp(t)
	a.showTab(tabSettings)
	a.render()
	s := a.screens[tabSettings].(*settingsScreen)
	key := settings.PlayerProtectOutput.String()
	sw, ok := s.fields[key].input.(*toggle)
	if !ok {
		t.Fatalf("no switch for %s", key)
	}
	test.Tap(sw)
	waitCall(t, core, proto.MethodSettingsSet)
	core.mu.Lock()
	last := core.sets[len(core.sets)-1]
	core.mu.Unlock()
	if last[key] != true {
		t.Errorf("settings.set sent %v", last)
	}
	if a.win.Canvas().Overlays().Top() == nil {
		t.Error("nothing said of the missing cable")
	}
}
