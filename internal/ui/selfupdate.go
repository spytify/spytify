package ui

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/internal/update"
	"github.com/spytify/spytify/pkg/proto"
)

// updateLaterKey keeps the release the user said Later to: it is not asked
// about again, and its button stays in the bar.
const updateLaterKey = "update-later"

type release struct{ tag, page string }

// The update itself; tests replace both.
var (
	updatePossible = update.Possible
	updateRun      = update.Run
)

// busy says whether a session runs or its takes are on their way to their
// files: an update would lose them.
func busy(s model.State) bool { return s.Recording() || len(encodingRows(s)) > 0 }

func (a *App) showUpdate(text string) {
	a.update.SetText(text)
	a.update.OnTapped = a.askUpdate
	a.update.Show()
	a.bar.Refresh()
}

// offerUpdate asks about a newer release once, as soon as nothing records
// and no other question is on the window.
func (a *App) offerUpdate() {
	if a.offer.tag == "" || a.offerAsked || a.last.Conn != model.Connected || busy(a.last) || a.win.Canvas().Overlays().Top() != nil {
		return
	}
	a.offerAsked = true
	a.askUpdate()
}

func (a *App) askUpdate() {
	if a.updating {
		return
	}
	r := a.offer
	if busy(a.last) {
		a.showError(errors.New(lang.UpdateBusy))
		return
	}
	self := updatePossible()
	version := versionName(r.tag)
	text, yes := fmt.Sprintf(lang.UpdateByHand, proto.Version), lang.UpdateDownload
	var content fyne.CanvasObject = textLabel(text)
	if self {
		text, yes = fmt.Sprintf(lang.UpdateSelf, version), lang.UpdateNow
		content = linkedText(text, version, func() { a.openURL(r.page) })
	}
	d := dialog.NewCustomWithoutButtons(lang.UpdateTitle, content, a.win)
	answer := func(ok bool) func() {
		return func() {
			d.Hide()
			switch {
			case !ok:
				a.fa.Preferences().SetString(updateLaterKey, r.tag)
			case self:
				a.startUpdate(r)
			default:
				a.openURL(r.page)
			}
		}
	}
	// Later keeps the focus the dialog opens with, drawn grey: only Update
	// is green.
	d.SetButtons([]fyne.CanvasObject{
		newThemed(newIconButton(lang.UpdateLater, theme.CancelIcon(), answer(false)), quietFocus{}),
		newLitButton(yes, theme.ConfirmIcon(), widget.HighImportance, answer(true)).lit,
	})
	showWide(a.win, d, text, answer(false))
	if self {
		// Past the link: the buttons are what the question is about.
		a.win.Canvas().FocusNext()
	}
}

// versionName is a release's tag as the app shows a version, v2.1.0.
func versionName(tag string) string {
	if strings.HasPrefix(tag, "v") {
		return tag
	}
	return "v" + tag
}

// linkedText is text centred on one line, the version in it a link that
// does open, or text as a label if version is not in it.
func linkedText(text, version string, open func()) fyne.CanvasObject {
	before, after, found := strings.Cut(text, version)
	if !found {
		return textLabel(text)
	}
	words := func(s string) fyne.CanvasObject {
		return widget.NewRichText(&widget.TextSegment{Text: s, Style: widget.RichTextStyle{Inline: true}})
	}
	// Set as rich text sets a link among words: each part without the
	// padding around its text, the line with it.
	pad := theme.InnerPadding()
	return container.NewCenter(container.New(layout.NewCustomPaddedLayout(pad, pad, pad, pad), container.New(layout.NewCustomPaddedHBoxLayout(0),
		container.New(unpadded{}, words(before)),
		container.New(unpadded{}, newHyperlink(version, open)),
		container.New(unpadded{}, words(after)),
	)))
}

// unpadded lays its one text widget out without the padding around its
// text.
type unpadded struct{}

func (unpadded) Layout(o []fyne.CanvasObject, s fyne.Size) {
	pad := theme.InnerPadding()
	o[0].Move(fyne.NewPos(-pad, -pad))
	o[0].Resize(s.AddWidthHeight(pad*2, pad*2))
}

func (unpadded) MinSize(o []fyne.CanvasObject) fyne.Size {
	pad := theme.InnerPadding()
	return o[0].MinSize().SubtractWidthHeight(pad*2, pad*2)
}

// quietFocus is the app's theme with the focus drawn in the grey of a
// hover rather than Fyne's green, which made a focused plain button look
// like the one that stands out.
type quietFocus struct{}

func (quietFocus) Color(n fyne.ThemeColorName, v fyne.ThemeVariant) color.Color {
	if n == theme.ColorNameFocus {
		n = theme.ColorNameHover
	}
	return fyne.CurrentApp().Settings().Theme().Color(n, v)
}

func (quietFocus) Font(s fyne.TextStyle) fyne.Resource {
	return fyne.CurrentApp().Settings().Theme().Font(s)
}

func (quietFocus) Icon(n fyne.ThemeIconName) fyne.Resource {
	return fyne.CurrentApp().Settings().Theme().Icon(n)
}

func (quietFocus) Size(n fyne.ThemeSizeName) float32 {
	return fyne.CurrentApp().Settings().Theme().Size(n)
}

func (a *App) startUpdate(r release) {
	a.noteAction("update")
	a.updating = true
	a.showUpdate(lang.Updating)
	a.calls.Go(func() {
		closed := false
		err := updateRun(context.Background(), r.tag, func() error {
			err := a.closeRecorder()
			closed = err == nil
			return err
		})
		fyne.Do(func() {
			if err == nil {
				// The new version opens once this one is closed.
				a.quitApp()
				return
			}
			a.updating = false
			a.showUpdate(fmt.Sprintf(lang.UpdateTo, r.tag))
			a.showError(err)
			if closed {
				a.StartDaemon()
			}
		})
	})
}

// closeRecorder ends the recorder for the update, unless it has something to
// record or save.
func (a *App) closeRecorder() error {
	if busy(a.m.Snapshot()) {
		return errors.New(lang.UpdateBusy)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if a.m.Snapshot().Conn != model.Connected {
		return nil
	}
	if err := a.link.Do(ctx, proto.MethodCoreShutdown, proto.CoreShutdownParams{}, nil); err != nil {
		return err
	}
	for end := time.Now().Add(recorderCloses); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if a.m.Snapshot().Conn != model.Connected {
			return nil
		}
	}
	return errors.New(lang.UpdateRecorder)
}

// recorderCloses is how long the recorder has to close.
const recorderCloses = 15 * time.Second
