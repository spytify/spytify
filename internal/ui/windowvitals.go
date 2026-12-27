package ui

import (
	"fmt"
	"strconv"
	"sync"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/layout"
)

// WindowVitals keeps the window's size for the crash vitals (package
// crash). A crash while the window is resized (#974) gives the new size in
// its trace; these say from what size, when the size last changed, and at
// how many pixels per point the window was drawn.
type WindowVitals struct {
	mu     sync.Mutex
	size   fyne.Size
	before fyne.Size
	at     time.Time
	pixels float32
}

// Vitals are the window's sizes, in points, or nothing before it is laid
// out; the size before comes once the window was resized. Safe from any
// goroutine.
func (v *WindowVitals) Vitals() map[string]string {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.at.IsZero() {
		return nil
	}
	out := map[string]string{
		"ui.window":                  sizeText(v.size),
		"ui.window_resized_at":       strconv.FormatInt(v.at.Unix(), 10),
		"ui.window_pixels_per_point": strconv.FormatFloat(float64(v.pixels), 'g', 3, 32),
	}
	if !v.before.IsZero() {
		out["ui.window_before"] = sizeText(v.before)
	}
	return out
}

// laidOut takes each layout of the window's content: a new size, or the
// same one, which keeps when it changed.
func (v *WindowVitals) laidOut(size fyne.Size, pixels float32, now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.pixels = pixels
	if size == v.size {
		return
	}
	v.before, v.size, v.at = v.size, size, now
}

func sizeText(s fyne.Size) string {
	return fmt.Sprintf("%.0fx%.0f", s.Width, s.Height)
}

// watchedSize lays the window's content out over the whole window, as a
// stack does, and tells v each size it takes. Fyne lays it out on the main
// goroutine before it draws the resized window.
type watchedSize struct {
	v *WindowVitals
	c fyne.Canvas
}

func (w watchedSize) Layout(objects []fyne.CanvasObject, size fyne.Size) {
	layout.NewStackLayout().Layout(objects, size)
	x, _ := w.c.PixelCoordinateForPosition(fyne.NewPos(100, 0))
	w.v.laidOut(size, float32(x)/100, time.Now())
}

func (w watchedSize) MinSize(objects []fyne.CanvasObject) fyne.Size {
	return layout.NewStackLayout().MinSize(objects)
}
