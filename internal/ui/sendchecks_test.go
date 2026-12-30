package ui

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/canvas"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// The tests of this file pin Send to the developers as it works today:
// what its dialog shows, and what leaves on Send, input by input.

// sendState is the app's state with these checks besides the recorder's
// passing ones, and n lines of log.
func sendState(a *App, checks []proto.Check, n int) model.State {
	s := a.last
	s.Info.Checks = append(slices.Clone(info().Checks), checks...)
	s.Logs = nil
	for i := range n {
		s.Logs = append(s.Logs, proto.LogEvent{TS: fmt.Sprintf("10:00:%02d", i), Level: proto.LogInfo, Msg: fmt.Sprintf("line %d", i)})
	}
	return s
}

// sendDialog is what the dialog of Send to the developers holds.
type sendDialog struct {
	top     fyne.CanvasObject
	body    *widget.Label
	keep    *check
	message *commentEntry
	preview string
	picture *fyne.Container // the window's picture, in the box that shows it
}

// readSendDialog finds the parts of the dialog on top, shown or not.
func readSendDialog(t *testing.T, a *App) sendDialog {
	t.Helper()
	d := sendDialog{top: overlay(t, a)}
	walk(d.top, func(o fyne.CanvasObject) bool {
		switch o := o.(type) {
		case *widget.Label:
			if o.TextStyle.Monospace {
				d.preview = o.Text
			} else if o.Text == lang.SendChecksText || o.Text == lang.SendChecksPicture {
				d.body = o
			}
		case *check:
			if o.Text == lang.SendPicture {
				d.keep = o
			}
		case *commentEntry:
			d.message = o
		case *fyne.Container:
			if len(o.Objects) == 1 {
				if img, ok := o.Objects[0].(*canvas.Image); ok && img.Image != nil {
					d.picture = o
				}
			}
		}
		return true
	})
	if d.body == nil || d.message == nil {
		t.Fatalf("the dialog shows %q", texts(d.top))
	}
	return d
}

// attachments are the names of the files the report carried, and the
// log's text.
func attachments(srv *fakesentry.Server) (names []string, log string) {
	for _, it := range srv.Items("attachment") {
		name, _ := it.Header["filename"].(string)
		names = append(names, name)
		if name == "spytifyd.log" {
			log = string(it.Payload)
		}
	}
	slices.Sort(names)
	return names, log
}

// feedbacks are the comments sent.
func feedbacks(srv *fakesentry.Server) []string {
	var out []string
	for _, it := range srv.Items("feedback") {
		contexts, _ := it.JSON()["contexts"].(map[string]any)
		fb, _ := contexts["feedback"].(map[string]any)
		msg, _ := fb["message"].(string)
		out = append(out, msg)
	}
	return out
}

// The dialog sends the checks that fail, but advice and the player not
// running, the last 50 lines of the log, the window's picture unless it is
// unticked, and the comment unless it is blank; it says what leaves first.
// Cancel sends nothing.
func TestSendToTheDevelopersSendsWhatItShows(t *testing.T) {
	failing := []proto.Check{
		{ID: proto.CheckFFmpeg, Name: "ffmpeg found", Detail: "not on PATH", Facts: map[string]string{"ffmpeg.path_entries": "12"}},
		{Name: "encoder", Detail: "no LAME", Advice: true},
		{ID: proto.CheckPlayerRunning, Name: "player running", Detail: "not running"},
	}
	for _, c := range []struct {
		name      string
		logs      int
		picture   bool   // a picture of the window can be taken
		untick    bool   // the picture is unticked
		comment   string // typed in the comment
		send      bool   // Send, or Cancel
		files     []string
		log       []string // the first and last lines of the log sent
		feedbacks []string
	}{
		{name: "all of it", logs: 60, picture: true, comment: "It stopped.", send: true,
			files: []string{"screenshot.png", "spytifyd.log"}, log: []string{"10:00:10 info line 10", "10:00:59 info line 59"}, feedbacks: []string{"It stopped."}},
		{name: "50 lines", logs: 50, picture: true, send: true,
			files: []string{"screenshot.png", "spytifyd.log"}, log: []string{"10:00:00 info line 0", "10:00:49 info line 49"}},
		{name: "the picture unticked, a blank comment", logs: 3, picture: true, untick: true, comment: "  \n ", send: true,
			files: []string{"spytifyd.log"}, log: []string{"10:00:00 info line 0", "10:00:02 info line 2"}},
		{name: "no picture, no log", send: true},
		{name: "cancelled", logs: 3, picture: true, comment: "It stopped."},
	} {
		t.Run(c.name, func(t *testing.T) {
			srv := fakesentry.New(t)
			a, m := privacyApp(t, srv, true)
			connect(t, a, m, true)
			quiet(a, srv)
			before := len(srv.Items("event"))
			if !c.picture {
				a.unpictured++
			}
			answers := 0
			var sent bool
			a.sendChecks(sendState(a, failing, c.logs), func(ok bool) { answers++; sent = ok })
			d := readSendDialog(t, a)
			if (d.keep != nil) != c.picture || (d.picture != nil) != c.picture {
				t.Fatalf("a picture shown %v, its box %v, want %v", d.picture != nil, d.keep != nil, c.picture)
			}
			body := lang.SendChecksText
			if c.picture {
				body = lang.SendChecksPicture
				if !d.keep.Checked {
					t.Error("the picture's box starts unticked")
				}
			}
			if d.body.Text != body {
				t.Errorf("the dialog says %q, want %q", d.body.Text, body)
			}
			if c.untick {
				d.keep.SetChecked(false)
				if d.body.Text != lang.SendChecksText || d.picture.Visible() {
					t.Errorf("unticked: the dialog says %q, the picture shown %v", d.body.Text, d.picture.Visible())
				}
				d.keep.SetChecked(true)
				if d.body.Text != lang.SendChecksPicture || !d.picture.Visible() {
					t.Errorf("ticked again: the dialog says %q, the picture shown %v", d.body.Text, d.picture.Visible())
				}
				d.keep.SetChecked(false)
			}
			// The preview: the failing check and its facts, and the log's end.
			if !strings.Contains(d.preview, "Checks that fail:\n  ffmpeg found: not on PATH\n    ffmpeg.path_entries: 12\n") ||
				strings.Contains(d.preview, "encoder") || strings.Contains(d.preview, "player running") {
				t.Errorf("the preview says %q", d.preview)
			}
			if hasLog := strings.Contains(d.preview, "End of the recorder's log:"); hasLog != (c.logs > 0) {
				t.Errorf("the preview's log: %q", d.preview)
			}
			if c.logs > 50 && (strings.Contains(d.preview, "line 9\n") || !strings.Contains(d.preview, "\n10:00:10 info line 10\n")) {
				t.Errorf("the preview's log is not the last 50 lines: %q", d.preview)
			}
			d.message.SetText(c.comment)
			if c.send {
				tapButton(t, d.top, lang.Send)
			} else {
				tapButton(t, d.top, lang.Cancel)
			}
			a.reports.Wait()
			quiet(a, srv)
			events := srv.Items("event")[before:]
			if !c.send {
				if len(events) != 0 || answers != 0 {
					t.Errorf("cancelled: %d events sent, %d answers", len(events), answers)
				}
				return
			}
			if len(events) != 1 || answers != 1 || !sent {
				t.Fatalf("%d events sent, %d answers, sent %v", len(events), answers, sent)
			}
			ev := events[0].JSON()
			contexts, _ := ev["contexts"].(map[string]any)
			checks, _ := contexts["checks"].(map[string]any)
			facts, _ := contexts["facts"].(map[string]any)
			if ev["message"] != "stuck: ffmpeg found" || len(checks) != 1 || checks["ffmpeg found"] != "not on PATH" || facts["ffmpeg.path_entries"] != "12" {
				t.Errorf("sent %v, checks %v, facts %v", ev["message"], checks, facts)
			}
			files, log := attachments(srv)
			if !slices.Equal(files, c.files) {
				t.Errorf("attachments %q, want %q", files, c.files)
			}
			if lines := strings.Split(log, "\n"); c.log != nil && (len(lines) != min(c.logs, 50) || lines[0] != c.log[0] || lines[len(lines)-1] != c.log[1]) {
				t.Errorf("the log sent: %d lines, %q ... %q, want %q", len(lines), lines[0], lines[len(lines)-1], c.log)
			}
			if got := feedbacks(srv); !slices.Equal(got, c.feedbacks) {
				t.Errorf("comments %q, want %q", got, c.feedbacks)
			}
		})
	}
}

// A report that does not leave, the bug tracker off, says so to the
// button, and nothing reaches the server.
func TestSendToTheDevelopersSaysWhenNothingLeft(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, false)
	connect(t, a, m, false)
	answers := 0
	sent := true
	a.sendChecks(sendState(a, []proto.Check{{ID: proto.CheckFFmpeg, Name: "ffmpeg found", Detail: "not on PATH"}}, 3), func(ok bool) { answers++; sent = ok })
	tapButton(t, overlay(t, a), lang.Send)
	a.reports.Wait()
	if answers != 1 || sent {
		t.Errorf("%d answers, sent %v", answers, sent)
	}
	if n := quiet(a, srv); n != 0 {
		t.Errorf("%d requests with the bug tracker off", n)
	}
}
