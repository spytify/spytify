package ui

import (
	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/theme"
)

// pillRow lays the app bar's pills out as an HBox does, each at its
// minimum width, but for shrinks: it takes the width left, up to whole,
// its text's whole width, and is cut below that. Its minimum is its own,
// cut short: a long text narrows the row, never widens the window.
type pillRow struct {
	shrinks fyne.CanvasObject
	whole   func() float32
}

func (l *pillRow) MinSize(objects []fyne.CanvasObject) fyne.Size {
	var size fyne.Size
	shown := 0
	for _, o := range objects {
		if !o.Visible() {
			continue
		}
		m := o.MinSize()
		size.Width += m.Width
		size.Height = max(size.Height, m.Height)
		shown++
	}
	if shown > 1 {
		size.Width += theme.Padding() * float32(shown-1)
	}
	return size
}

func (l *pillRow) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	left := max(0, size.Width-l.MinSize(objects).Width)
	x := float32(0)
	for _, o := range objects {
		if !o.Visible() {
			continue
		}
		w := o.MinSize().Width
		if o == l.shrinks {
			// A pixel more: Fyne cuts a text given just its own width.
			w += min(left, max(0, l.whole()+1-w))
		}
		o.Move(fyne.NewPos(x, 0))
		o.Resize(fyne.NewSize(w, size.Height))
		x += w + theme.Padding()
	}
}
