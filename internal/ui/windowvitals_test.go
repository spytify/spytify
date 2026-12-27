package ui

import (
	"strconv"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/spytify/spytify/internal/ui/link"
	"github.com/spytify/spytify/internal/ui/model"
)

// The crash vitals say the window's size, the one before it and when it
// changed (#974); a layout at the same size keeps when it changed.
func TestWindowVitalsFollowTheWindowsSize(t *testing.T) {
	fa := test.NewTempApp(t)
	fa.Preferences().SetBool(firstRunKey, true)
	m := model.New()
	v := &WindowVitals{}
	if got := v.Vitals(); got != nil {
		t.Fatalf("before the window, vitals %v", got)
	}
	a := New(fa, link.New("", m), m, Options{StateDir: t.TempDir(), ManualRender: true, NoUpdateCheck: true, WindowVitals: v})
	t.Cleanup(a.calls.Wait)
	if got := v.Vitals(); got["ui.window"] != "920x640" || got["ui.window_pixels_per_point"] != "1" || got["ui.window_resized_at"] == "" {
		t.Fatalf("opened, vitals %v", got)
	} else if before, ok := got["ui.window_before"]; ok {
		t.Errorf("opened, the size before is %q, want none", before)
	}

	before := time.Now().Unix()
	a.win.Resize(fyne.NewSize(1470, 956))
	got := v.Vitals()
	if got["ui.window"] != "1470x956" || got["ui.window_before"] != "920x640" {
		t.Errorf("resized, vitals %v", got)
	}
	at, err := strconv.ParseInt(got["ui.window_resized_at"], 10, 64)
	if err != nil || at < before || at > time.Now().Unix() {
		t.Errorf("resized at %q, the test started at %d", got["ui.window_resized_at"], before)
	}

	a.win.Content().Refresh()
	if again := v.Vitals(); again["ui.window_resized_at"] != got["ui.window_resized_at"] || again["ui.window_before"] != "920x640" {
		t.Errorf("laid out again at the same size, vitals %v", again)
	}
}
