package ui

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"

	"github.com/spytify/spytify/internal/telemetry"
	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/opengl"
)

// told is what NoWindow asked tell to show.
type told []struct{ title, text string }

// tellings replaces tell for the test, which on Windows shows a message box
// that waits for someone to press OK, and keeps what it is asked to show.
func tellings(t *testing.T) *told {
	got := &told{}
	saved := tell
	tell = func(_ fyne.App, title, text string) {
		*got = append(*got, struct{ title, text string }{title, text})
	}
	t.Cleanup(func() { tell = saved })
	return got
}

// want checks that one message was asked for, titled Spytify, holding each
// of texts.
func (g *told) want(t *testing.T, texts ...string) {
	t.Helper()
	if len(*g) != 1 || (*g)[0].title != lang.Spytify {
		t.Fatalf("told %q, want one message titled %q", *g, lang.Spytify)
	}
	for _, want := range texts {
		if !strings.Contains((*g)[0].text, want) {
			t.Errorf("told %q, which lacks %q", (*g)[0].text, want)
		}
	}
}

func TestNoWindowIsReportedOnceTheChoiceWasShown(t *testing.T) {
	noGL := fmt.Errorf("%w: none of the screen's 12 pixel formats is drawn by a driver", opengl.ErrNoDriver)
	for _, c := range []struct {
		name     string
		seen, on bool
		sent     bool
	}{
		{"shown and on", true, true, true},
		{"never shown", false, true, false},
		{"off", true, false, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := fakesentry.New(t)
			fa := test.NewTempApp(t)
			fa.Preferences().SetBool(privacySeenKey, c.seen)
			tel := telemetry.New(telemetry.Options{DSN: srv.DSN(), Prefs: fa.Preferences(), ProblemSampleRate: 1})
			t.Cleanup(tel.Close)
			asked := tellings(t)
			NoWindow(fa, tel, map[string]any{trackerKey: c.on}, noGL)
			asked.want(t, lang.NoWindow, "12 pixel formats")
			tel.Flush(2 * time.Second)
			if !c.sent {
				time.Sleep(200 * time.Millisecond)
				if n := srv.Requests(); n != 0 {
					t.Fatalf("%d requests reached Sentry", n)
				}
				return
			}
			ev := srv.Wait(t, "event", 1)[0].JSON()
			if ev["message"] != "blocked: no_opengl" {
				t.Errorf("message %v", ev["message"])
			}
			ctx, _ := ev["contexts"].(map[string]any)
			problem, _ := ctx["problem"].(map[string]any)
			if detail, _ := problem["detail"].(string); !strings.Contains(detail, "12 pixel formats") {
				t.Errorf("detail %q, want what the check found", detail)
			}
		})
	}
}

// A launch with no display is counted apart from one with no OpenGL.
func TestNoDisplayIsReportedByItsOwnReason(t *testing.T) {
	srv := fakesentry.New(t)
	fa := test.NewTempApp(t)
	fa.Preferences().SetBool(privacySeenKey, true)
	tel := telemetry.New(telemetry.Options{DSN: srv.DSN(), Prefs: fa.Preferences(), ProblemSampleRate: 1})
	t.Cleanup(tel.Close)
	asked := tellings(t)
	NoWindow(fa, tel, map[string]any{trackerKey: true}, fmt.Errorf("%w: PlatformUnavailable", opengl.ErrNoDisplay))
	asked.want(t, lang.NoDisplay, "PlatformUnavailable")
	tel.Flush(2 * time.Second)
	if ev := srv.Wait(t, "event", 1)[0].JSON(); ev["message"] != "blocked: no_display" {
		t.Errorf("message %v", ev["message"])
	}
}

func TestTheLaunchSaysWhetherTheWindowIsDrawnInSoftware(t *testing.T) {
	for _, software := range []bool{false, true} {
		t.Run(strconv.FormatBool(software), func(t *testing.T) {
			srv := fakesentry.New(t)
			a, m := privacyApp(t, srv, true)
			a.opts.SoftwareOpenGL = software
			connect(t, a, m, true)
			a.reports.Wait()
			a.tel.Flush(2 * time.Second)
			if got := launchLog(t, srv).Attrs["software_opengl"]; got != strconv.FormatBool(software) {
				t.Errorf("software_opengl %q, want %v", got, software)
			}
		})
	}
}
