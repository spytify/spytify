package ui

import (
	"slices"
	"sync"
	"unicode"
	"unicode/utf8"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/ui/lang"
)

// Escape closes the modal on top of the window, as its Close, Cancel or No
// does. Fyne 2.8.2 hands Escape to the control focused, or to the window
// when nothing is, and neither its dialogs nor its controls take it: the
// app's controls pass it on to their window, the window takes it when
// nothing is focused, and the app's dialogs have the app's buttons.

var (
	escapesMu sync.Mutex
	// escapes is, for each window's canvas, what Escape does to each modal
	// shown on it.
	escapes = map[fyne.Canvas]map[fyne.CanvasObject]func(){}
)

// closesOnEscape makes Escape do close to the modal just shown on w, the
// overlay on top, and gives the modal the focus.
func closesOnEscape(w fyne.Window, close func()) {
	c := w.Canvas()
	shown := c.Overlays().List()
	escapesMu.Lock()
	closes := escapes[c]
	if closes == nil {
		closes = map[fyne.CanvasObject]func(){}
		escapes[c] = closes
	}
	// The modals closed by their buttons are gone.
	for o := range closes {
		if !slices.Contains(shown, o) {
			delete(closes, o)
		}
	}
	if top := c.Overlays().Top(); top != nil {
		closes[top] = close
	}
	escapesMu.Unlock()
	focusFirst(w)
}

// escape closes the modal on top of c, as its Close, Cancel or No does.
func escape(c fyne.Canvas) {
	if c == nil {
		return
	}
	top := c.Overlays().Top()
	escapesMu.Lock()
	close := escapes[c][top]
	delete(escapes[c], top)
	escapesMu.Unlock()
	if close != nil {
		close()
	}
}

// escapeFrom passes Escape on from the control o to its window.
func escapeFrom(o fyne.CanvasObject, e *fyne.KeyEvent) {
	if e.Name == fyne.KeyEscape {
		escape(fyne.CurrentApp().Driver().CanvasForObject(o))
	}
}

// newDialog is Fyne's dialog with the app's buttons: dismiss, then
// confirm, which stands out, with Fyne's cross and tick, or dismiss alone.
// A button closes the dialog, then answers, yes for confirm. Once the
// dialog is shown, closesOnEscape takes no, which answers as dismiss does.
func newDialog(w fyne.Window, title string, content fyne.CanvasObject, dismiss, confirm string, answered func(bool)) (d *dialog.CustomDialog, no func()) {
	d = dialog.NewCustomWithoutButtons(title, content, w)
	answer := func(yes bool) func() {
		return func() {
			d.Hide()
			if answered != nil {
				answered(yes)
			}
		}
	}
	if confirm == "" {
		d.SetButtons([]fyne.CanvasObject{newButton(dismiss, answer(false))})
	} else {
		d.SetButtons([]fyne.CanvasObject{
			newIconButton(dismiss, theme.CancelIcon(), answer(false)),
			newLitButton(confirm, theme.ConfirmIcon(), widget.HighImportance, answer(true)).lit,
		})
	}
	return d, answer(false)
}

// showDialog shows newDialog's dialog at size, or at its own if size is
// zero, and Escape answers it as dismiss does.
func showDialog(w fyne.Window, title string, content fyne.CanvasObject, dismiss, confirm string, size fyne.Size, answered func(bool)) {
	d, no := newDialog(w, title, content, dismiss, confirm, answered)
	if !size.IsZero() {
		d.Resize(size)
	}
	d.Show()
	closesOnEscape(w, no)
}

// showText is Fyne's text dialog with the app's buttons: the message
// centred and wrapped, the dialog as wide as it reads on one line, up to
// 600 or nine tenths of the window, as Fyne's is.
func showText(w fyne.Window, title, message, dismiss, confirm string, answered func(bool)) *dialog.CustomDialog {
	d, no := newDialog(w, title, textLabel(message), dismiss, confirm, answered)
	showWide(w, d, message, no)
	return d
}

// choice is a button of choose: its words and icon, whether it stands out,
// and what it does once the dialog closed.
type choice struct {
	text string
	icon fyne.Resource
	lit  bool
	do   func()
}

// choose is showText with a button for each choice, in order, the first
// answering as Escape does.
func choose(w fyne.Window, title, message string, choices ...choice) *dialog.CustomDialog {
	d := dialog.NewCustomWithoutButtons(title, textLabel(message), w)
	answer := func(c choice) func() {
		return func() {
			d.Hide()
			if c.do != nil {
				c.do()
			}
		}
	}
	var buttons []fyne.CanvasObject
	for _, c := range choices {
		if c.lit {
			buttons = append(buttons, newLitButton(c.text, c.icon, widget.HighImportance, answer(c)).lit)
		} else {
			buttons = append(buttons, newIconButton(c.text, c.icon, answer(c)))
		}
	}
	d.SetButtons(buttons)
	showWide(w, d, message, answer(choices[0]))
	return d
}

func textLabel(message string) *widget.Label {
	return &widget.Label{Text: message, Alignment: fyne.TextAlignCenter, Wrapping: fyne.TextWrapWord}
}

// showWide shows d, its message centred and wrapped, as wide as the
// message reads on one line, up to 600 or nine tenths of the window, as
// Fyne's is; Escape does no.
func showWide(w fyne.Window, d *dialog.CustomDialog, message string, no func()) {
	// Fyne's dialog pads its content with 32 across, and a padding each side.
	oneLine := widget.NewLabel(message).MinSize().Width + 32 + theme.Padding()*2
	size := fyne.NewSize(min(oneLine, 600, w.Canvas().Size().Width*.9), 0)
	d.Resize(size)
	d.Show()
	// Its text wraps at the dialog's width, known once shown; the overlay
	// centres the dialog again as it lays it out.
	d.Resize(size)
	if top := w.Canvas().Overlays().Top(); top != nil {
		top.Refresh()
	}
	closesOnEscape(w, no)
}

// ask is dialog.ShowConfirm: No, then Yes.
func ask(w fyne.Window, title, message string, answered func(bool)) {
	showText(w, title, message, lang.No, lang.Yes, answered)
}

// inform is dialog.ShowInformation: OK.
func inform(w fyne.Window, title, message string) {
	showText(w, title, message, lang.OK, "", nil)
}

// capitalized is s with its first letter upper case, as Fyne's error dialog
// shows an error.
func capitalized(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}

// check is widget.Check, which passes Escape on to its window.
type check struct {
	widget.Check
}

func newCheck(label string) *check {
	c := &check{}
	c.Text = label
	c.ExtendBaseWidget(c)
	return c
}

func (c *check) TypedKey(e *fyne.KeyEvent) { escapeFrom(c, e) }

// hyperlink is widget.Hyperlink, which passes Escape on to its window. It
// has no URL, which Fyne would open itself: tapped, or Space while it is
// focused, it runs tapped, which calls openURL.
type hyperlink struct {
	widget.Hyperlink
}

func newHyperlink(text string, tapped func()) *hyperlink {
	l := &hyperlink{}
	l.Text = text
	l.OnTapped = tapped
	l.ExtendBaseWidget(l)
	return l
}

func (l *hyperlink) TypedKey(e *fyne.KeyEvent) {
	escapeFrom(l, e)
	l.Hyperlink.TypedKey(e)
}
