package ui

import (
	"testing"

	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/cable"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
)

// The setting that needs VB-CABLE asks to install it first, only when it is
// missing, and stays off when the user says no here or to Windows.
func TestTheVirtualOutputOffersItsCable(t *testing.T) {
	offered, install := cableOffered, cableInstall
	t.Cleanup(func() { cableOffered, cableInstall = offered, install })
	_, _, s := settingsApp(t)
	key := settings.PlayerProtectOutput.String()

	cableOffered = func() bool { return false }
	if s.offerCable(key, nil) {
		t.Error("asked with nothing to install")
	}
	cableOffered = func() bool { return true }
	if s.offerCable(settings.PlayerMuteOutput.String(), nil) {
		t.Error("asked for a setting that needs no cable")
	}
	// Its author's page opens in the browser, and the question stays.
	open := openLink
	t.Cleanup(func() { openLink = open })
	var opened string
	openLink = func(l string) error { opened = l; return nil }
	s.offerCable(key, func(bool) {})
	links := visible[*widget.Hyperlink](s.app.win.Canvas().Overlays().Top())
	if len(links) != 1 {
		t.Fatalf("%d links in the question, want its author's page", len(links))
	}
	snapshot(t, s.app, "cable")
	links[0].OnTapped()
	if opened != "https://www.vb-cable.com" {
		t.Errorf("the link opened %q", opened)
	}
	tapButton(t, s.app.win.Canvas().Overlays().Top(), lang.CableNotNow)

	for name, c := range map[string]struct {
		yes  bool
		err  error
		want bool
	}{
		"not now":            {yes: false},
		"installed":          {yes: true, want: true},
		"refused to Windows": {yes: true, err: cable.ErrCancelled},
		"after a restart":    {yes: true, err: cable.ErrNotSeen, want: true},
	} {
		ran := false
		cableInstall = func() error { ran = true; return c.err }
		got := make(chan bool, 1)
		if !s.offerCable(key, func(ok bool) { got <- ok }) {
			t.Fatalf("%s: did not ask", name)
		}
		press := lang.CableNotNow
		if c.yes {
			press = lang.CableInstall
		}
		tapButton(t, s.app.win.Canvas().Overlays().Top(), press)
		if ok := <-got; ok != c.want || ran != c.yes {
			t.Errorf("%s: the setting on %v, installed %v; want %v and %v", name, ok, ran, c.want, c.yes)
		}
		for o := s.app.win.Canvas().Overlays(); o.Top() != nil; {
			o.Remove(o.Top())
		}
	}
}
