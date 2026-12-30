package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/telemetry"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// screenshotWidth is the width of the window's picture in Send to the
// developers, which fits the dialog.
const screenshotWidth = 480

// sendChecks shows what the diagnostics' report holds, and sends it on
// Send.
func (a *App) sendChecks(s model.State, sent func(ok bool)) {
	var failing []proto.Check
	for _, c := range a.diagChecks(s) {
		if needsAttention(c) {
			failing = append(failing, c)
		}
	}
	var log []string
	lines := s.Logs
	if len(lines) > 50 {
		lines = lines[len(lines)-50:]
	}
	for _, l := range lines {
		log = append(log, l.TS+" "+string(l.Level)+" "+l.Msg)
	}
	// The window as it shows under this dialog, which is not open yet.
	report := telemetry.Checks{Failing: failing, Log: log, Screenshot: a.picture()}
	without := lang.SendChecksText
	body := widget.NewLabel(without)
	body.Wrapping = fyne.TextWrapWord
	preview := container.NewVBox()
	// keep, ticked, sends the picture; unticked, the dialog and the
	// report leave it out.
	var keep *check
	if shot := report.Screenshot; shot != nil {
		with := lang.SendChecksPicture
		img := canvas.NewImageFromImage(shot)
		img.FillMode = canvas.ImageFillContain
		b := shot.Bounds()
		img.SetMinSize(fyne.NewSize(screenshotWidth, screenshotWidth*float32(b.Dy())/float32(b.Dx())))
		// At the left, as the log's long lines widen what scrolls.
		pic := container.NewHBox(img)
		preview.Add(pic)
		keep = newCheck(lang.SendPicture)
		keep.OnChanged = func(on bool) {
			if on {
				body.SetText(with)
				pic.Show()
			} else {
				body.SetText(without)
				pic.Hide()
			}
		}
		keep.SetChecked(true)
	}
	preview.Add(widget.NewLabelWithStyle(a.tel.ChecksPreview(report), fyne.TextAlignLeading, fyne.TextStyle{Monospace: true}))
	scroll := container.NewScroll(preview)
	scroll.SetMinSize(fyne.NewSize(0, 160))
	content := container.NewVBox(body, newFold(lang.WhatWillBeSent, scroll))
	if keep != nil {
		content.Add(keep)
	}
	message := newCommentEntry()
	message.SetPlaceHolder(lang.CommentHint)
	content.Add(message)
	showDialog(a.win, lang.SendToDevelopers, content, lang.Cancel, lang.Send, fyne.NewSize(560, 420), func(send bool) {
		if !send {
			return
		}
		if keep != nil && !keep.Checked {
			report.Screenshot = nil
		}
		text := message.Text
		// A report that does not leave is no error to show: the button
		// says so and the app goes on.
		a.reports.Go(func() {
			err := a.tel.SendChecks(report, text)
			fyne.Do(func() { sent(err == nil) })
		})
	})
}
