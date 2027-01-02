package ui

import (
	"cmp"
	"fmt"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// The Record tab's alerts of the player's output device (model.OutputAlert)
// end with a Don't show again link: the preference it sets keeps that kind
// off the Record tab, on this computer. Diagnostics still says it, in the
// player output check, with a link that shows it there again.
var outputHiddenKeys = map[model.OutputAlert]string{
	model.OutputLowRate: "low-rate-output-hidden",
	model.OutputNone:    "no-output-hidden",
	model.OutputMono:    "mono-output-hidden",
}

// outputAlertHidden says whether the user chose not to see alert on the
// Record tab again.
func (a *App) outputAlertHidden(alert model.OutputAlert) bool {
	key, ok := outputHiddenKeys[alert]
	return ok && a.fa.Preferences().Bool(key)
}

// hideOutputAlert keeps alert off the Record tab, or shows it there again.
func (a *App) hideOutputAlert(alert model.OutputAlert, hide bool) {
	if key, ok := outputHiddenKeys[alert]; ok {
		a.fa.Preferences().SetBool(key, hide)
	}
	a.scheduleRender()
}

// sessionOutputAlert is what is wrong with the output the player plays to
// while a session records: only silence heard is the recorder's warning.
func (a *App) sessionOutputAlert(s model.State) model.OutputAlert {
	silent := s.LastError != nil && s.LastError.Code == proto.ErrorCaptureSilent && s.LastError.Msg != ""
	return model.OutputAlertOf(s.Target.Output, silent, a.goos)
}

// lastOutput is the output the recorder said last: the one the player
// plays to while a session records, else the last session's, nil before
// any.
func lastOutput(s model.State) *proto.PlayerOutput {
	return cmp.Or(s.Target.Output, s.LastOutput)
}

// outputCheck is Diagnostics' player output check, of lastOutput: only
// silence heard is the player heard check failing.
func (a *App) outputCheck(s model.State) (proto.Check, bool) {
	return model.OutputCheck(lastOutput(s), checkFails(s.Info.Checks, proto.CheckPlayerHeard), a.goos)
}

// outputSegments say found of alert, the output o's, then, for an alert of
// quality, a link to where o is set back to the player's quality
// (model.SoundSettings), then advice, which a link to VB-Cable's site
// ends, in style, the links in its size.
func (a *App) outputSegments(alert model.OutputAlert, o proto.PlayerOutput, found, advice string, style widget.RichTextStyle) []widget.RichTextSegment {
	segs := []widget.RichTextSegment{&widget.TextSegment{Text: found, Style: style}}
	if link, target := model.SoundSettings(alert, o, a.goos); link != "" {
		segs = append(segs,
			&widget.TextSegment{Text: " " + lang.SetStereo + " ", Style: style},
			&widget.HyperlinkSegment{Text: link, SizeName: style.SizeName, OnTapped: func() { a.openSoundSettings(target) }},
			&widget.TextSegment{Text: " " + lang.IfItOffersIt, Style: style})
	}
	return append(segs,
		&widget.TextSegment{Text: " " + advice + " ", Style: style},
		&widget.HyperlinkSegment{Text: lang.VBCable, SizeName: style.SizeName, OnTapped: func() { a.openURL(vbCableURL) }},
		&widget.TextSegment{Text: ".", Style: style})
}

// openSoundSettings opens target, where model.SoundSettings says an output
// is set back to the player's quality, through the shell as a web page:
// Windows' Settings opens its ms-settings link, macOS opens Audio MIDI
// Setup. The step it notes names no device.
func (a *App) openSoundSettings(target string) {
	a.noteAction("open sound settings")
	_ = openLink(target)
}

// newOutputDetail is Diagnostics' player output detail: a text that names
// the device, which the window's picture covers, and the link that shows
// its alert on the Record tab again, which ends its last line, or sits
// under it, as on the Record tab.
func (l *logsScreen) newOutputDetail() fyne.CanvasObject {
	l.outputDetail = widget.NewRichText()
	l.outputDetail.Wrapping = fyne.TextWrapWord
	l.app.maskAlways(l.outputDetail)
	l.showAgain = widget.NewHyperlink(lang.ShowAgain, nil)
	l.showAgain.SizeName = theme.SizeNameCaptionText
	l.showAgain.Hide()
	return newEndLink(l.outputDetail, l.showAgain)
}

// setOutputDetail has Diagnostics' player output row say check c: the
// output, the last session's once it ended, or what is wrong with it and
// what to do, with a link that shows its alert on the Record tab again
// once the user hid it there.
func (l *logsScreen) setOutputDetail(c proto.Check, s model.State) {
	style := widget.RichTextStyle{ColorName: theme.ColorNamePlaceHolder, SizeName: theme.SizeNameCaptionText, Inline: true}
	o := lastOutput(s)
	alert := model.OutputCheckAlert(c)
	var segs []widget.RichTextSegment
	hidden := false
	switch {
	case o == nil:
	case alert == model.OutputFine:
		text := model.OutputText(*o)
		if s.Target.Output == nil {
			text = fmt.Sprintf(lang.PlayerOutputLast, text)
		}
		segs = []widget.RichTextSegment{&widget.TextSegment{Text: text, Style: style}}
	default:
		found, advice := model.AlertText(alert, *o, s.PlayedTo, playerName(s.Info))
		segs = l.app.outputSegments(alert, *o, found, advice, style)
		hidden = l.app.outputAlertHidden(alert)
	}
	l.outputDetail.Segments = segs
	l.outputDetail.Refresh()
	l.showAgain.OnTapped = func() { l.app.hideOutputAlert(alert, false) }
	show(l.showAgain, hidden)
}
