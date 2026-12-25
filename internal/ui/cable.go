package ui

import (
	"errors"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/cable"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
)

// cableURL is its author's page, which the question links to.
const cableURL = "https://www.vb-cable.com"

// The virtual cable's installation; tests replace both.
var (
	cableOffered = cable.Offered
	cableInstall = cable.Install
)

// offerCable asks to install VB-CABLE when key is the setting that needs it,
// it is missing and this build has it. It says whether it asked: done then
// gets the answer, true once the cable is there or will be after a restart.
func (s *settingsScreen) offerCable(key string, done func(bool)) bool {
	if key != settings.PlayerProtectOutput.String() || !cableOffered() {
		return false
	}
	a := s.app
	site := widget.NewHyperlink(lang.CableSite, nil)
	site.OnTapped = func() { a.openURL(cableURL) }
	content := container.NewVBox(textLabel(lang.CableText), container.NewCenter(site))
	d, no := newDialog(a.win, lang.CableTitle, content, lang.CableNotNow, lang.CableInstall, func(yes bool) {
		if !yes {
			done(false)
			return
		}
		a.calls.Go(func() {
			err := cableInstall()
			fyne.Do(func() {
				switch {
				case errors.Is(err, cable.ErrCancelled):
					done(false)
				case errors.Is(err, cable.ErrNotSeen):
					showText(a.win, lang.CableTitle, lang.CableRestart, lang.Close, "", nil)
					done(true)
				case err != nil:
					a.showError(err)
					done(false)
				default:
					done(true)
				}
			})
		})
	})
	showWide(a.win, d, lang.CableText, no)
	// Past the link: the buttons are what the question is about.
	a.win.Canvas().FocusNext()
	return true
}
