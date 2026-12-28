package ui

import (
	"fyne.io/fyne/v2/container"

	vbcable "github.com/spytify/spytify/internal/cable"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
)

// cableMissing says whether VB-CABLE is missing; tests replace it. The
// package is imported as vbcable: the tests name an output cable.
var cableMissing = vbcable.Missing

// sayCableMissing tells the user, as they turn on key, that VB-CABLE is
// missing when key is the setting that records through it, and links to its
// site, vbCableURL, as the Record tab's output alerts do: Spytify never
// installs it. It says whether it told. The setting stays on, and the
// recorder records as before until the cable is there.
func (s *settingsScreen) sayCableMissing(key string) bool {
	if key != settings.PlayerProtectOutput.String() || !cableMissing() {
		return false
	}
	a := s.app
	site := newHyperlink(lang.CableSite, func() { a.openURL(vbCableURL) })
	content := container.NewVBox(textLabel(lang.CableText), container.NewCenter(site))
	d, no := newDialog(a.win, lang.CableTitle, content, lang.OK, "", nil)
	showWide(a.win, d, lang.CableText, no)
	return true
}
