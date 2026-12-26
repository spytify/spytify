package ui

import (
	"context"
	"errors"
	"image/color"
	"slices"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// The question about a newer release waits for the end of a session, comes
// once, and stays away after Later while the button stays.
func TestAnUpdateIsOfferedOnceNothingRecords(t *testing.T) {
	possible, run := updatePossible, updateRun
	t.Cleanup(func() { updatePossible, updateRun = possible, run })
	updatePossible = func() bool { return true }
	a, m := connectedTestApp(t, defaults())
	top := func() bool { return a.win.Canvas().Overlays().Top() != nil }

	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	a.render()
	a.offer = release{tag: "9.0.0", page: "https://x/9"}
	a.render()
	if top() {
		t.Fatal("asked during a session")
	}
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	a.render()
	if !top() {
		t.Fatal("not asked once the session ended")
	}
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateLater)
	a.render()
	if top() || a.fa.Preferences().String(updateLaterKey) != "9.0.0" {
		t.Error("asked again after Later")
	}

	// From the button: refused while a session runs, then done.
	quits := 0
	a.quitApp = func() { quits++ }
	ran := make(chan string, 2)
	updateRun = func(_ context.Context, tag string, _ func() error) error { ran <- tag; return nil }
	a.askUpdate()
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateNow)
	if tag := <-ran; tag != "9.0.0" {
		t.Errorf("updated to %q", tag)
	}
	a.calls.Wait()
	if quits != 1 {
		t.Errorf("the app quit %d times, want 1", quits)
	}
}

// A copy that cannot update itself leads to the page, and a failed update
// leaves the app open.
func TestAnUpdateByHandOpensThePage(t *testing.T) {
	possible, run, open := updatePossible, updateRun, openLink
	t.Cleanup(func() { updatePossible, updateRun, openLink = possible, run, open })
	var opened string
	openLink = func(l string) error { opened = l; return nil }
	a, _ := connectedTestApp(t, defaults())
	a.offer, a.offerAsked = release{tag: "9.0.0", page: "https://x/9"}, true
	updatePossible = func() bool { return false }
	a.askUpdate()
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateDownload)
	if opened != "https://x/9" {
		t.Errorf("opened %q", opened)
	}

	updatePossible = func() bool { return true }
	updateRun = func(context.Context, string, func() error) error { return errors.New("no network") }
	a.quitApp = func() { t.Error("the app quit though the update failed") }
	a.askUpdate()
	tapButton(t, a.win.Canvas().Overlays().Top(), lang.UpdateNow)
	a.calls.Wait()
	if a.updating || a.win.Canvas().Overlays().Top() == nil {
		t.Error("the failure is not told")
	}
}

// askAbout2_1_0 shows the question about 2.1.0, a release this copy can
// update itself to, and gives what the dialog shows and the pages opened.
func askAbout2_1_0(t *testing.T, look string) (*App, fyne.CanvasObject, *[]string) {
	t.Helper()
	possible, open := updatePossible, openLink
	t.Cleanup(func() { updatePossible, openLink = possible, open })
	updatePossible = func() bool { return true }
	opened := &[]string{}
	openLink = func(l string) error { *opened = append(*opened, l); return nil }
	values := defaults()
	values["app.theme"] = look
	a, _ := connectedTestApp(t, values)
	a.offer, a.offerAsked = release{tag: "2.1.0", page: "https://github.com/spytify/spytify/releases/tag/2.1.0"}, true
	a.askUpdate()
	top := a.win.Canvas().Overlays().Top()
	if top == nil {
		t.Fatal("nothing asked")
	}
	return a, top, opened
}

// The question names the new release, never the version installed, and its
// version is a link to that release's page; the title is plain text, with
// no version.
func TestTheUpdateQuestionLinksToTheRelease(t *testing.T) {
	a, top, opened := askAbout2_1_0(t, "dark")
	all := texts(top)
	var titles []string
	for _, l := range visible[*widget.Label](top) {
		titles = append(titles, l.Text)
	}
	if want := "New version available"; !slices.Equal(titles, []string{want}) {
		t.Errorf("the title is %q, want %q in plain text", titles, want)
	}
	// The links as the window holds them, to find where they are drawn.
	var links []fyne.CanvasObject
	walk(top, func(o fyne.CanvasObject) bool {
		if !o.Visible() {
			return false
		}
		if l, ok := as[*widget.Hyperlink](o); ok {
			links = append(links, o)
			if l.Text != "v2.1.0" {
				t.Errorf("a link reads %q", l.Text)
			}
		}
		return true
	})
	if len(links) != 1 {
		t.Fatalf("%d links in %q, want the question's v2.1.0", len(links), all)
	}
	// Clicked where it is drawn, on the question's line, below the title.
	at, size := a.fa.Driver().AbsolutePositionForObject(links[0]), links[0].Size()
	if !slices.Contains(all, "Do you want to update to the latest version ") || !slices.Contains(all, " now?") {
		t.Errorf("v2.1.0 is not a link in the question: %q", all)
	}
	if title := visible[*widget.Label](top); len(title) == 1 && at.Y < a.fa.Driver().AbsolutePositionForObject(title[0]).Y+title[0].MinSize().Height {
		t.Errorf("the link is drawn at %v, in the title", at)
	}
	test.TapCanvas(a.win.Canvas(), at.Add(fyne.NewPos(size.Width/2, size.Height/2)))
	if want := "https://github.com/spytify/spytify/releases/tag/2.1.0"; len(*opened) != 1 || (*opened)[0] != want {
		t.Errorf("the link opened %q, want %s", *opened, want)
	}
}

// The question only asks, in one line: no word on what an update does, nor
// on the version installed.
func TestTheUpdateQuestionOnlyAsks(t *testing.T) {
	_, top, _ := askAbout2_1_0(t, "dark")
	var said []string
	for _, s := range texts(top) {
		if !slices.Contains(said, s) {
			said = append(said, s)
		}
	}
	slices.Sort(said)
	want := []string{" now?", "Do you want to update to the latest version ", "Later", "New version available", "Update", "v2.1.0"}
	if !slices.Equal(said, want) {
		t.Errorf("the question says %q, want %q", said, want)
	}
	if contains(said, proto.Version) {
		t.Errorf("the question names the version installed, %s: %q", proto.Version, said)
	}
}

// Later has the focus the question opens with, as every dialog's first
// button, but only Update is drawn green: Fyne's focus is green, and Later
// drawn with it looked like the button to press.
func TestLaterIsNotDrawnAsTheButtonThatStandsOut(t *testing.T) {
	for _, look := range []string{"dark", "light"} {
		t.Run(look, func(t *testing.T) {
			// Fyne's test canvas reads the clock only when it captures, and
			// there drops the renderers that clock says went unused for a
			// minute. After a minute of tests that capture nothing, the
			// dialog would be made by a clock a minute late: the capture
			// below would drop its renderers, and the window would draw no
			// dialog where its buttons are. A capture first sets the clock.
			test.NewCanvas().Capture()
			a, top, _ := askAbout2_1_0(t, look)
			c := a.win.Canvas()
			if focusName(a, c.Focused()) != lang.UpdateLater {
				t.Fatalf("the question opens with %s focused, want Later", focusName(a, c.Focused()))
			}
			img := c.Capture()
			// fill is the colour a button is filled with, by its right
			// edge, past its text.
			fill := func(text string) color.NRGBA {
				o := buttonObjects(top, text)
				if len(o) != 1 {
					t.Fatalf("%d %q buttons", len(o), text)
				}
				at, size := a.fa.Driver().AbsolutePositionForObject(o[0]), o[0].Size()
				return nrgba(img.At(int(at.X+size.Width-4), int(at.Y+size.Height/2)))
			}
			green := func(c color.NRGBA) bool { return int(c.G) > int(c.R)+40 && int(c.G) > int(c.B)+40 }
			if later := fill(lang.UpdateLater); green(later) || max(later.R, later.G, later.B)-min(later.R, later.G, later.B) > 16 {
				t.Errorf("Later is filled with %v, not a plain button's grey", later)
			}
			if update := fill(lang.UpdateNow); !green(update) {
				t.Errorf("Update is filled with %v, not green", update)
			}
		})
	}
}

func TestTheRecorderIsNotClosedWhileItRecords(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateWaiting}))
	if err := a.closeRecorder(); err == nil || err.Error() != lang.UpdateBusy {
		t.Errorf("got %v", err)
	}
	m.SetConn(model.Disconnected, "")
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	if err := a.closeRecorder(); err != nil {
		t.Errorf("no recorder to close: %v", err)
	}
}
