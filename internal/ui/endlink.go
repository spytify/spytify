package ui

import (
	"cmp"
	"fmt"
	"math"
	"strings"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"
)

// endLink lays a link out after a text that wraps: at the right end of
// the text's last line when what is left of that line fits it, else on a
// line of its own under the text, at the right. Either way the link's right
// edge is the text's. A hidden link leaves the text alone.
//
// Fyne keeps where a rich text wraps to itself, so whether the link fits is
// found out on a copy of the text, laid out at the same width with a word
// as wide as the link at its end: the link fits when that word leaves the
// copy as tall as the text.
type endLink struct {
	text *widget.RichText
	link *widget.Hyperlink

	// The last answer of fits, for the width and text it was for: MinSize
	// runs on every frame.
	key  string
	fit  bool
	copy *widget.RichText
}

// newEndLink is text, with link after it.
func newEndLink(text *widget.RichText, link *widget.Hyperlink) *fyne.Container {
	return container.New(&endLink{text: text, link: link}, text, link)
}

func (l *endLink) Layout(_ []fyne.CanvasObject, size fyne.Size) {
	// The text's height follows its width: lay its lines out at the width
	// first.
	l.text.Move(fyne.Position{})
	l.text.Resize(fyne.NewSize(size.Width, l.text.Size().Height))
	text := fyne.NewSize(size.Width, l.text.MinSize().Height)
	l.text.Resize(text)
	if !l.link.Visible() {
		return
	}
	link := l.link.MinSize()
	y := text.Height - link.Height
	if !l.fits(size.Width) {
		y = text.Height + theme.Padding()
	}
	l.link.Move(fyne.NewPos(size.Width-link.Width, y))
	l.link.Resize(link)
}

func (l *endLink) MinSize([]fyne.CanvasObject) fyne.Size {
	text := l.text.MinSize()
	if !l.link.Visible() {
		return text
	}
	link := l.link.MinSize()
	size := fyne.NewSize(max(text.Width, link.Width), text.Height)
	if !l.fits(l.text.Size().Width) {
		size.Height += theme.Padding() + link.Height
	}
	return size
}

// fits says whether the link fits at the end of the text's last line, the
// text being width wide.
func (l *endLink) fits(width float32) bool {
	if width <= 0 || len(l.text.Segments) == 0 {
		return false
	}
	th := l.text.Theme()
	style := widget.RichTextStyleInline
	for _, seg := range l.text.Segments {
		if t, ok := seg.(*widget.TextSegment); ok {
			style = t.Style
		}
	}
	size := th.Size(cmp.Or(style.SizeName, theme.SizeNameText))
	// A word at least as wide as the link, which wrapping cannot split
	// unless it is wider than a line.
	zero := fyne.MeasureText("0", size, style.TextStyle).Width
	word := " " + strings.Repeat("0", int(math.Ceil(float64(l.link.MinSize().Width/zero))))
	key := fmt.Sprint(width, "|", size, "|", word, "|", l.text.String())
	if key == l.key {
		return l.fit
	}
	segs := make([]widget.RichTextSegment, 0, len(l.text.Segments)+1)
	for _, seg := range l.text.Segments {
		// Copies: a rich text takes its text segments as its own.
		switch s := seg.(type) {
		case *widget.TextSegment:
			c := *s
			segs = append(segs, &c)
		case *widget.HyperlinkSegment:
			c := *s
			segs = append(segs, &c)
		default:
			segs = append(segs, seg)
		}
	}
	tall := l.copyHeight(segs, width)
	longer := l.copyHeight(append(segs, &widget.TextSegment{Text: word, Style: style}), width)
	l.key, l.fit = key, longer <= tall+0.5
	return l.fit
}

// copyHeight is the height of segs laid out as the text, width wide.
func (l *endLink) copyHeight(segs []widget.RichTextSegment, width float32) float32 {
	if l.copy == nil {
		l.copy = widget.NewRichText()
		l.copy.Wrapping = l.text.Wrapping
	}
	l.copy.Segments = segs
	l.copy.Resize(fyne.NewSize(width, 0))
	l.copy.Refresh()
	return l.copy.MinSize().Height
}
