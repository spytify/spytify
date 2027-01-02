package ui

import (
	"bytes"
	"fmt"
	"math"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// playsTo is the recorder saying the player, running, plays to o.
func playsTo(t *testing.T, o *proto.PlayerOutput) proto.Event {
	return event(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 4242, Output: o})
}

// headset is a Bluetooth headset in call mode.
var headset = &proto.PlayerOutput{Name: "Headset (Hands-Free)", Rate: 16000}

// The app bar says the output device the player plays to while a session
// records, after its status: its name and rate, and that it is the default
// output while the player had no audio session yet. The player's own
// output, once the recorder says it, takes the default one's place. With
// the session over, nothing reads the output: the bar no longer says one.
// A name too long for the bar is cut short: the window is no wider for it.
func TestTheBarSaysTheOutputThePlayerPlaysTo(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	feedSession(t, m)
	a.render()
	if a.device.Visible() {
		t.Fatalf("the bar says the output %q before the recorder said one", a.device.String())
	}
	narrowest := a.win.Content().MinSize()
	says := func(want string) {
		t.Helper()
		a.render()
		if !a.device.Visible() || a.device.String() != want || !contains(texts(a.bar), want) {
			t.Fatalf("the bar shows the output %v, saying %q; want %q", a.device.Visible(), a.device.String(), want)
		}
		if a.status.Text != "Player is running" || a.output.String() != "FLAC" {
			t.Fatalf("the bar says %q and %q around it", a.status.Text, a.output.String())
		}
	}
	m.Apply(playsTo(t, &proto.PlayerOutput{Name: "Speakers (Realtek(R) Audio)", Rate: 48000, Default: true}))
	says("Speakers (Realtek(R) Audio) · 48 kHz (default output)")
	m.Apply(playsTo(t, &proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}))
	says("Arctis Pro Wireless Game · 48 kHz")
	if got := shown(a.device); got != "Arctis Pro Wireless Game · 48 kHz" {
		t.Errorf("the bar shows %q of the output", got)
	}
	snapshot(t, a, "player-output")

	long := "Headset Earphone (Arctis Pro Wireless Chat) · 16 kHz (default output)"
	m.Apply(playsTo(t, &proto.PlayerOutput{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 16000, Default: true}))
	says(long)
	if got := a.win.Content().MinSize(); got.Width > narrowest.Width {
		t.Errorf("the window's narrowest is %v wide with the output said, %v without", got.Width, narrowest.Width)
	}
	a.win.Resize(narrowest)
	a.render()
	if got := shown(a.device); !strings.HasSuffix(got, "…") || !strings.HasPrefix(long, strings.TrimSuffix(got, "…")) {
		t.Errorf("at the narrowest, the bar shows %q of the output, want its start and an ellipsis", got)
	}
	snapshot(t, a, "player-output-narrow")
	a.win.Resize(fyne.NewSize(920, 640))

	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	m.Apply(playsTo(t, nil))
	a.render()
	if a.device.Visible() {
		t.Fatalf("the bar still says the output %q after the session", a.device.String())
	}
}

// lowRateWarned is a session whose player plays to a headset at 16 kHz,
// which the recorder warns of, as it did before it said the output.
func lowRateWarned(t *testing.T, m *model.Model) {
	t.Helper()
	m.Apply(playsTo(t, headset))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Msg: "the capture is 16000 Hz 2ch f32le: tracks will sound like a phone call",
		Source: &proto.AudioSource{SampleRate: 16000, Channels: 2}}))
}

// On Windows and macOS, an output device below 44.1 kHz is said on the
// Record tab by name, with a link to its sound settings and one to a
// virtual device's site, in place of the warning of a capture in low
// quality. It follows the device: it goes once the player plays to one at
// 48 kHz again.
func TestAnOutputBelow44kHzShowsABannerWithALink(t *testing.T) {
	opened := fakeBrowser(t)
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	feedSession(t, m)
	lowRateWarned(t, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	want := `Player audio goes through "Headset (Hands-Free)" at 16 kHz instead of 44.1 kHz. Set it to stereo, 48 kHz, in Sound settings if it offers it. ` +
		`To have lossless output audio, use a virtual device like VB-Cable.`
	if !r.outputRow.Visible() || r.outputAlert.String() != want {
		t.Fatalf("the banner shows %v, saying %q; want %q", r.outputRow.Visible(), r.outputAlert.String(), want)
	}
	if r.alertRow.Visible() {
		t.Errorf("the warning of a capture in low quality shows as well: %q", r.alert.String())
	}
	links := visible[*widget.Hyperlink](r.outputAlert)
	if len(links) != 2 || links[0].Text != lang.SoundSettings || links[1].Text != "VB-Cable" {
		t.Fatalf("the banner's links: %d", len(links))
	}
	snapshot(t, a, "player-output-low-rate")
	// A Hyperlink in a rich text spans the line: only its text is tapped.
	h := links[1]
	test.TapAt(h, fyne.NewPos(h.MinSize().Width/2, h.Size().Height/2))
	if !slices.Equal(*opened, []string{"https://vb-cable.com"}) {
		t.Fatalf("the browser opened %q, want VB-Cable's site", *opened)
	}
	// The recorder said no endpoint id: the Sound page, which lists the
	// outputs.
	tapText(links[0])
	if !slices.Equal(*opened, []string{"https://vb-cable.com", "ms-settings:sound"}) {
		t.Fatalf("the shell opened %q, want Sound settings last", *opened)
	}

	m.Apply(playsTo(t, &proto.PlayerOutput{Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000}))
	a.render()
	if r.outputRow.Visible() {
		t.Fatalf("the banner still says %q with the output at 48 kHz", r.outputAlert.String())
	}
	// Until the recorder withdraws it, its own warning shows.
	if !r.alertRow.Visible() {
		t.Error("the warning of a capture in low quality is hidden with no banner in its place")
	}
}

// On Linux, no banner: PipeWire already has a virtual output for the
// player. The recorder's own warning of a capture in low quality shows, as
// it did, and Diagnostics link to no sound settings.
func TestNoBannerOnLinux(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	a.goos = "linux"
	feedSession(t, m)
	lowRateWarned(t, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if r.outputRow.Visible() {
		t.Fatalf("the banner says %q on Linux", r.outputAlert.String())
	}
	if !r.alertRow.Visible() || r.alert.String() == "" {
		t.Error("the warning of a capture in low quality is hidden")
	}
	if !a.device.Visible() {
		t.Error("the bar does not say the output the recorder said")
	}
	if all := texts(diagnostics(t, a)); contains(all, lang.SetStereo) {
		t.Errorf("on Linux, diagnostics offer sound settings: %q", all)
	}
	for _, h := range visible[*widget.Hyperlink](overlay(t, a)) {
		if h.Text == lang.SoundSettings || h.Text == lang.AudioMIDISetup {
			t.Errorf("on Linux, diagnostics link to %q", h.Text)
		}
	}
}

// An output device at 44.1 kHz or more brings no banner, as most do: the
// bar says it, and that is all.
func TestNoBannerAt44kHzOrMore(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	feedSession(t, m)
	r := a.screens[tabRecord].(*recordScreen)
	for _, rate := range []int{44100, 48000, 96000} {
		m.Apply(playsTo(t, &proto.PlayerOutput{Name: "Speakers", Rate: rate}))
		a.render()
		if r.outputRow.Visible() || !a.device.Visible() {
			t.Errorf("at %d Hz: banner %v saying %q, the bar saying the output %v", rate, r.outputRow.Visible(), r.outputAlert.String(), a.device.Visible())
		}
	}
}

// The output device's name is the user's: a problem's report says nothing
// of it, and its picture of the window covers it, in the app bar and in
// the Record tab's banner.
func TestAReportSaysNothingOfTheOutput(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	a.goos = "windows"
	connect(t, a, m, true)
	a.win.Resize(fyne.NewSize(920, 900))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(playsTo(t, headset))
	a.showTab(tabRecord)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if !a.device.Visible() || !r.outputRow.Visible() {
		t.Fatalf("the bar shows the output %v, the banner %v", a.device.Visible(), r.outputRow.Visible())
	}
	img := a.picture()
	if img == nil {
		t.Fatal("no picture of the window")
	}
	if !covered(a, img, a.device) {
		t.Error("the bar's output device shows in the picture")
	}
	if !covered(a, img, r.outputAlert) {
		t.Error("the banner's output device shows in the picture")
	}
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorEncode, Msg: "ffmpeg exited with 1"}))
	ev := reported(t, a, srv)
	for _, it := range srv.Items("event") {
		if bytes.Contains(it.Payload, []byte("Hands-Free")) {
			t.Errorf("the report names the output device: %s", it.Payload)
		}
	}
	if ev.JSON()["message"] == nil {
		t.Error("no problem reported")
	}
}

// arctis is the player's own output, a wireless headset; speakers is the
// default output.
var (
	arctis   = &proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}
	speakers = &proto.PlayerOutput{Name: "Speakers (Realtek(R) Audio)", Rate: 48000, Default: true}
)

// noOutput is a session on goos whose player played to the headset, which
// went to sleep: the recorder records from the default output and hears
// only silence, which the player heard check says too.
func noOutput(t *testing.T, a *App, m *model.Model, goos string) {
	t.Helper()
	a.goos = goos
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(playsTo(t, arctis))
	m.Apply(playsTo(t, speakers))
	heard := proto.Check{ID: proto.CheckPlayerHeard, Name: "player heard", Detail: "only silence from the capture while the player played"}
	in := m.Snapshot().Info
	in.Checks = append(slices.Clone(in.Checks), heard)
	if goos == "windows" {
		// A Windows recorder's checks, as the pictures show them.
		in = windowsInfo(heard)
	}
	m.SetInfo(in)
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureSilent, Msg: "only silence from the capture for 10s while the player plays"}))
	a.render()
}

// tapText taps h on its text: a Hyperlink answers a tap there only, and in
// a rich text it spans the line.
func tapText(h *widget.Hyperlink) {
	test.TapAt(h, fyne.NewPos(h.MinSize().Width/2, h.Size().Height/2))
}

// tapLink taps the link that says text under o, which shows.
func tapLink(t *testing.T, o fyne.CanvasObject, text string) {
	t.Helper()
	for _, h := range visible[*widget.Hyperlink](o) {
		if h.Text == text {
			tapText(h)
			return
		}
	}
	t.Fatalf("no link %q in %q", text, texts(o))
}

// On Windows, while only silence is heard and the player plays to no
// output that is on, the Record tab says so in place of the line of only
// silence: it names the output the player played to, which may be asleep,
// says to bring the player back if it plays on another device, as on the
// account's phone (#802), and offers a virtual device, which never sleeps.
// It goes when sound comes back.
func TestNoOutputSaysWhereThePlayerPlayed(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	feedSession(t, m)
	noOutput(t, a, m, "windows")
	r := a.screens[tabRecord].(*recordScreen)
	want := `Spytify hears nothing: Player plays to no output that is on. "Arctis Pro Wireless Game", where it played, may be asleep or disconnected. ` +
		`If Player says it plays on another device, such as your phone or a TV, choose this computer in its list of devices. ` +
		`To keep recording when an output sleeps, use a virtual device like VB-Cable.`
	if !r.outputRow.Visible() || r.outputAlert.String() != want {
		t.Fatalf("the alert shows %v, saying %q; want %q", r.outputRow.Visible(), r.outputAlert.String(), want)
	}
	if r.alertRow.Visible() {
		t.Errorf("the line of only silence shows as well: %q", r.alert.String())
	}
	var links []string
	for _, h := range visible[*widget.Hyperlink](r.outputRow) {
		links = append(links, h.Text)
	}
	if !slices.Equal(links, []string{lang.VBCable, lang.DontShowAgain}) {
		t.Errorf("the alert's links: %q", links)
	}
	snapshot(t, a, "player-no-output")

	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureSilent}))
	a.render()
	if r.outputRow.Visible() {
		t.Fatalf("the alert still says %q with sound again", r.outputAlert.String())
	}
}

// Elsewhere the recorder's line of only silence shows, as it did: macOS
// says no default output, Linux has a virtual output for the player.
func TestNoOutputIsSaidOnWindowsOnly(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		a, m := connectedTestApp(t, defaults())
		feedSession(t, m)
		noOutput(t, a, m, goos)
		r := a.screens[tabRecord].(*recordScreen)
		if r.outputRow.Visible() || !r.alertRow.Visible() || r.alert.String() != fmt.Sprintf(lang.OnlySilenceHeard, "Player") {
			t.Errorf("%s: the output's alert %v saying %q, the line %v saying %q", goos, r.outputRow.Visible(), r.outputAlert.String(), r.alertRow.Visible(), r.alert.String())
		}
	}
}

// lastLine is where the last line of text ends, and its top, in the
// window: the right of its last row's ink, as text drew it.
func lastLine(a *App, text *widget.RichText) (top, right float32) {
	at := a.fa.Driver().AbsolutePositionForObject(text)
	top = -1
	objs := test.WidgetRenderer(text).Objects()
	for _, o := range objs {
		if o.Visible() && o.Position().Y > top {
			top = o.Position().Y
		}
	}
	for _, o := range objs {
		if o.Visible() && o.Position().Y > top-1 {
			right = max(right, o.Position().X+o.MinSize().Width)
		}
	}
	return at.Y + top, at.X + right
}

// endsTheText checks link against text, as shown: their right edges meet.
// On the text's last line, the link leaves a gap after its ink and reaches
// no lower; under it, that line had no room for it. It says whether the
// link is on the last line.
func endsTheText(t *testing.T, a *App, text *widget.RichText, link *widget.Hyperlink) bool {
	t.Helper()
	d := a.fa.Driver()
	tp, lp := d.AbsolutePositionForObject(text), d.AbsolutePositionForObject(link)
	textRight, linkRight := tp.X+text.Size().Width, lp.X+link.Size().Width
	bottom := tp.Y + text.Size().Height
	if textRight-linkRight > 1 || linkRight-textRight > 1 {
		t.Errorf("at %v wide, the link's right edge is at %v, the text's at %v", text.Size().Width, linkRight, textRight)
	}
	top, ink := lastLine(a, text)
	inner := text.Theme().Size(theme.SizeNameInnerPadding)
	if lp.Y < bottom-1 {
		if gap := lp.X + inner - ink; gap < 2*inner || lp.Y+inner < top-1 || lp.Y+link.Size().Height > bottom+1 {
			t.Errorf("at %v wide, the link at %v leaves %v after the last line's ink, which ends at %v, %v; the text ends at %v", text.Size().Width, lp, gap, ink, top, bottom)
		}
		return true
	}
	free := textRight - inner - ink
	room := link.MinSize().Width + fyne.MeasureText(" 0", text.Theme().Size(theme.SizeNameText), fyne.TextStyle{}).Width + inner + 2
	if free >= room {
		t.Errorf("at %v wide, the link is under the text with %v left on its last line, for %v", text.Size().Width, free, link.MinSize().Width)
	}
	return false
}

// longName is an output's name longer than a line of the narrowest window.
const longName = "Headphones (Arctis Pro Wireless Game) - Chat channel of the USB audio device with a name longer than any line"

// alerts are the Record tab's two output alerts, the no output one with a
// long name.
var alerts = map[string]func(t *testing.T, a *App, m *model.Model){
	"low rate": func(t *testing.T, a *App, m *model.Model) { a.goos = "windows"; lowRateWarned(t, m) },
	"no output, a long name": func(t *testing.T, a *App, m *model.Model) {
		a.goos = "windows"
		m.Apply(playsTo(t, &proto.PlayerOutput{Name: longName, Rate: 48000}))
		noOutput(t, a, m, "windows")
		m.Apply(playsTo(t, &proto.PlayerOutput{Name: longName, Rate: 48000}))
		m.Apply(playsTo(t, speakers))
	},
}

// alertAt is the Record tab with alert, the window w wide, laid out.
func alertAt(t *testing.T, alert func(*testing.T, *App, *model.Model), w float32) (*App, *recordScreen) {
	t.Helper()
	a, m := connectedTestApp(t, defaults())
	feedSession(t, m)
	alert(t, a, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	resizeTo(a, w)
	if !r.outputRow.Visible() || !r.dontShow.Visible() {
		t.Fatalf("the alert shows %v, Don't show this again %v", r.outputRow.Visible(), r.dontShow.Visible())
	}
	return a, r
}

// resizeTo lays the window out w wide, twice: a text that wraps is as tall
// as its width makes it once the window was laid out at that width.
func resizeTo(a *App, w float32) {
	a.win.Resize(fyne.NewSize(w, 900))
	a.win.Content().Refresh()
	a.win.Content().Refresh()
}

// Don't show this again ends the alert's last line when that line leaves
// room for it, as a short one does: at the width where it is shortest, the
// alert is no taller for it.
func TestDontShowAgainEndsAShortLastLine(t *testing.T) {
	for name, alert := range alerts {
		a, r := alertAt(t, alert, 920)
		narrowest, widest, margin := alertWidths(a, r)
		best, freest := float32(0), float32(-1)
		for w := narrowest; w <= widest; w += 3 {
			alertWidth(r, w)
			_, ink := lastLine(a, r.outputAlert)
			at := a.fa.Driver().AbsolutePositionForObject(r.outputAlert)
			if free := at.X + r.outputAlert.Size().Width - ink; free > freest {
				best, freest = w, free
			}
		}
		resizeTo(a, best+margin)
		if !endsTheText(t, a, r.outputAlert, r.dontShow) {
			t.Errorf("%s: at %v wide, the last line has %v left, and the link is under it, %q", name, best+margin, freest, r.outputAlert.String())
		}
		if h, text := r.dontShow.Position().Y+r.dontShow.Size().Height, r.outputAlert.Size().Height; h > text+1 {
			t.Errorf("%s: the alert is %v tall for a text %v tall", name, h, text)
		}
		if name == "low rate" {
			snapshot(t, a, "player-output-dont-show-inline")
		}
	}
}

// alertWidths are the widths of the alert's panel from the window's
// narrowest to 1400 wide, and the window's width less the panel's.
func alertWidths(a *App, r *recordScreen) (narrowest, widest, margin float32) {
	resizeTo(a, a.win.Content().MinSize().Width)
	narrowest = r.outputRow.Size().Width
	resizeTo(a, 1400)
	widest = r.outputRow.Size().Width
	return narrowest, widest, 1400 - widest
}

// alertWidth lays the alert's panel alone out w wide, as the window would
// at that width less its margin: laying the whole window out at each width
// took minutes under -race.
func alertWidth(r *recordScreen, w float32) {
	for range 2 {
		r.outputRow.Resize(fyne.NewSize(w, r.outputRow.MinSize().Height))
	}
}

// A last line with no room left for Don't show this again leaves it under
// the text, at the right: for the low rate, and for no output, which says
// three sentences before its link.
func TestDontShowAgainGoesUnderAFullLastLine(t *testing.T) {
	for name, c := range map[string]struct {
		alert func(*testing.T, *App, *model.Model)
		shot  string
	}{
		"low rate":  {alerts["low rate"], "player-output-dont-show-below"},
		"no output": {func(t *testing.T, a *App, m *model.Model) { noOutput(t, a, m, "windows") }, "player-no-output-dont-show-below"},
	} {
		a, r := alertAt(t, c.alert, 920)
		narrowest, widest, margin := alertWidths(a, r)
		// The width at which the last line ends nearest the text's right.
		best, fullest := float32(0), float32(math.MaxFloat32)
		for w := narrowest; w <= widest; w += 3 {
			alertWidth(r, w)
			_, ink := lastLine(a, r.outputAlert)
			at := a.fa.Driver().AbsolutePositionForObject(r.outputAlert)
			if free := at.X + r.outputAlert.Size().Width - ink; free < fullest {
				best, fullest = w, free
			}
		}
		resizeTo(a, best+margin)
		if endsTheText(t, a, r.outputAlert, r.dontShow) {
			t.Errorf("%s: at %v wide, the last line has %v left, and the link is on it", name, best+margin, fullest)
		}
		snapshot(t, a, c.shot)
	}
}

// From the window's narrowest to wide, Don't show this again never
// overlaps the text, ends where it ends, and goes under it only when its
// last line has no room: both happen.
func TestDontShowAgainNeverOverlapsTheText(t *testing.T) {
	for name, alert := range alerts {
		a, r := alertAt(t, alert, 920)
		narrowest, widest, _ := alertWidths(a, r)
		placed := map[bool]int{}
		for w := narrowest; w <= widest; w += 5 {
			alertWidth(r, w)
			placed[endsTheText(t, a, r.outputAlert, r.dontShow)]++
		}
		if placed[true] == 0 || placed[false] == 0 {
			t.Errorf("%s: from %v to %v wide, the link ended the last line at %d widths, went under it at %d", name, narrowest, widest, placed[true], placed[false])
		}
	}
}

// Don't show this again keeps that kind of alert off the Record tab, and
// the recorder's warning it replaced: Diagnostics still says it, with a
// link that shows it there again, which ends its detail as Don't show this
// again ends the alert. Other kinds still show.
func TestDontShowAgainKeepsTheAlertInDiagnosticsOnly(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	a.win.Resize(fyne.NewSize(920, 900))
	feedSession(t, m)
	lowRateWarned(t, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if !r.outputRow.Visible() || !r.dontShow.Visible() {
		t.Fatalf("the alert shows %v, Don't show this again %v", r.outputRow.Visible(), r.dontShow.Visible())
	}
	// At 920 wide, the text's last line has room for the link.
	if !endsTheText(t, a, r.outputAlert, r.dontShow) {
		t.Error("Don't show this again is under the text's last line")
	}
	tapText(r.dontShow)
	a.render()
	if r.outputRow.Visible() || r.alertRow.Visible() {
		t.Fatalf("after Don't show this again, the alert shows %v, the warning %v saying %q", r.outputRow.Visible(), r.alertRow.Visible(), r.alert.String())
	}
	if !a.fa.Preferences().Bool("low-rate-output-hidden") {
		t.Error("the choice is not kept")
	}

	all := texts(diagnostics(t, a))
	found := `Player audio goes through "Headset (Hands-Free)" at 16 kHz instead of 44.1 kHz.`
	if !contains(all, lang.CheckLowRateOutput) || !contains(all, found) || !contains(all, lang.ShowAgain) {
		t.Fatalf("diagnostics without the output under 44.1 kHz and %q: %q", lang.ShowAgain, all)
	}
	l := a.screens[tabLogs].(*logsScreen)
	endsTheText(t, a, l.outputDetail, l.showAgain)
	snapshot(t, a, "diagnostics-player-output-hidden")
	tapLink(t, overlay(t, a), lang.ShowAgain)
	a.render()
	if a.fa.Preferences().Bool("low-rate-output-hidden") || contains(texts(overlay(t, a)), lang.ShowAgain) {
		t.Errorf("after %s: hidden %v, the diagnostics say %q", lang.ShowAgain, a.fa.Preferences().Bool("low-rate-output-hidden"), texts(overlay(t, a)))
	}
	tapButton(t, overlay(t, a), lang.Close)
	a.render()
	if !r.outputRow.Visible() {
		t.Fatal("the alert does not show again")
	}

	tapText(r.dontShow)
	noOutput(t, a, m, "windows")
	if !r.outputRow.Visible() || r.outputKind != model.OutputNone {
		t.Errorf("no output hidden with the output under 44.1 kHz: shows %v, saying %q", r.outputRow.Visible(), r.outputAlert.String())
	}
}

// Diagnostics say the output the player plays to among the checks that
// pass, and the last session's once it ended: the recorder says it only
// while it records. Before any, there is no such row.
func TestDiagnosticsSayThePlayerOutput(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	if all := texts(diagnostics(t, a)); contains(all, lang.CheckPlayerOutput) {
		t.Fatalf("a player output row before the recorder said an output: %q", all)
	}
	tapButton(t, overlay(t, a), lang.Close)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(playsTo(t, arctis))
	a.render()
	if all := texts(diagnostics(t, a)); !contains(all, lang.CheckPlayerOutput) || !contains(all, "Arctis Pro Wireless Game · 48 kHz") {
		t.Fatalf("diagnostics while recording: %q", all)
	}
	tapButton(t, overlay(t, a), lang.Close)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateIdle}))
	m.Apply(playsTo(t, nil))
	a.render()
	if all := texts(diagnostics(t, a)); !contains(all, "Arctis Pro Wireless Game · 48 kHz, in the last session") {
		t.Fatalf("diagnostics after the session: %q", all)
	}
}

// Checks sent to the developers say nothing of the output device: the
// player output check is advice, which is never sent, and the picture of
// the window covers its detail in Diagnostics.
func TestSentChecksSayNothingOfTheOutput(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	a.win.Resize(fyne.NewSize(920, 900))
	noOutput(t, a, m, "windows")
	all := texts(diagnostics(t, a))
	if !contains(all, lang.CheckNoOutput) || !contains(all, lang.KeepRecording+" ") {
		t.Fatalf("diagnostics without the player on no output: %q", all)
	}
	l := a.screens[tabLogs].(*logsScreen)
	img := a.picture()
	if img == nil || !covered(a, img, l.outputDetail) {
		t.Fatal("the player output's detail shows in the picture")
	}
	snapshot(t, a, "diagnostics-player-no-output")
	tapButton(t, overlay(t, a), lang.SendToDevelopers)
	tapButton(t, overlay(t, a), lang.Send)
	ev := srv.Wait(t, "event", 1)[0]
	for _, word := range []string{"Arctis", "Realtek", "Speakers", string(model.CheckPlayerOutput)} {
		if bytes.Contains(ev.Payload, []byte(word)) {
			t.Errorf("the checks sent say %q: %s", word, ev.Payload)
		}
	}
	if !bytes.Contains(ev.Payload, []byte("player heard")) {
		t.Errorf("the checks sent leave out the player heard check: %s", ev.Payload)
	}
}

// Outputs that can disappear, as the Windows recorder says them: a USB
// headset, Bluetooth headphones and a screen's HDMI output. cable is
// VB-Cable, a virtual device, which never disappears.
var (
	usbHeadset    = &proto.PlayerOutput{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 48000, Kind: "headset", Bus: "usb"}
	btHeadphones  = &proto.PlayerOutput{Name: "Headphones (Bose QC45)", Rate: 48000, Kind: "headphones", Bus: "bluetooth"}
	hdmiScreen    = &proto.PlayerOutput{Name: "LG ULTRAGEAR (NVIDIA High Definition Audio)", Rate: 48000, Kind: "display", Bus: "hdaudio"}
	cable         = &proto.PlayerOutput{Name: "CABLE Input (VB-Audio Virtual Cable)", Rate: 48000, Kind: "speakers", Bus: "root"}
	realtekOutput = &proto.PlayerOutput{Name: "Speakers (Realtek(R) Audio)", Rate: 48000, Kind: "speakers", Bus: "hdaudio"}
)

// Outputs as the macOS recorder says them, by their transport type: AirPods,
// an AirPlay receiver and a screen's DisplayPort output can disappear;
// BlackHole, a virtual device, the Mac's own speakers and a Thunderbolt
// audio interface never do.
var (
	macAirPods     = &proto.PlayerOutput{Name: "Jo's AirPods Pro", Rate: 48000, Bus: "bluetooth"}
	macAirPlay     = &proto.PlayerOutput{Name: "Living Room", Rate: 44100, Bus: "airplay"}
	macScreen      = &proto.PlayerOutput{Name: "LG UltraFine", Rate: 48000, Kind: "display", Bus: "displayport"}
	macVirtual     = &proto.PlayerOutput{Name: "BlackHole 2ch", Rate: 48000, Bus: "virtual"}
	macSpeakers    = &proto.PlayerOutput{Name: "MacBook Pro Speakers", Rate: 48000, Bus: "builtin"}
	macThunderbolt = &proto.PlayerOutput{Name: "Apollo Twin X", Rate: 48000, Bus: "thunderbolt"}
)

// On Windows, Diagnostics advises against an output that can disappear:
// the player output row says what it is and when it goes, then offers a
// virtual device with a link to VB-Cable's site, in the picture's blur.
// The Record tab says nothing of it, and Diagnostics offers no Show it on
// the Record tab again: it was never there.
func TestDiagnosticsAdviseAgainstAnOutputThatCanDisappear(t *testing.T) {
	opened := fakeBrowser(t)
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	// A Windows recorder's helper, and no warning: the checks fit the
	// dialog, so the pictures show every row.
	in := info()
	in.Platform = "windows/amd64"
	for i, c := range in.Checks {
		if c.ID == proto.CheckHelper {
			in.Checks[i].Detail, in.Checks[i].Args = `C:\Users\listener\Spytify\spytify-tap.exe`, []string{`C:\Users\listener\Spytify\spytify-tap.exe`}
		}
	}
	in.Warnings = nil
	m.SetInfo(in)
	a.win.Resize(fyne.NewSize(920, 900))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	r := a.screens[tabRecord].(*recordScreen)
	for _, c := range []struct {
		o        *proto.PlayerOutput
		found    string
		snapshot string
	}{
		{usbHeadset, `Player plays to "Headset Earphone (Arctis Pro Wireless Chat)", a USB headset, which goes away when it is unplugged or turned off.`, "diagnostics-output-usb"},
		{btHeadphones, `Player plays to "Headphones (Bose QC45)", Bluetooth headphones, which go away when they turn off or go out of range.`, "diagnostics-output-bluetooth"},
		{hdmiScreen, `Player plays to "LG ULTRAGEAR (NVIDIA High Definition Audio)", a screen's HDMI or DisplayPort output, which goes away when the screen sleeps or is unplugged.`, "diagnostics-output-hdmi"},
	} {
		m.Apply(playsTo(t, c.o))
		a.render()
		if r.outputRow.Visible() {
			t.Fatalf("%s: the Record tab says %q", c.o.Name, r.outputAlert.String())
		}
		all := texts(diagnostics(t, a))
		if !contains(all, lang.CheckOutputCanVanish) || !contains(all, c.found) || !contains(all, lang.KeepRecordingAlways+" ") || contains(all, lang.ShowAgain) {
			t.Fatalf("%s: diagnostics %q", c.o.Name, all)
		}
		l := a.screens[tabLogs].(*logsScreen)
		if img := a.picture(); img == nil || !covered(a, img, l.outputDetail) {
			t.Fatalf("%s: the player output's detail shows in the picture", c.o.Name)
		}
		snapshot(t, a, c.snapshot)
		tapLink(t, overlay(t, a), lang.VBCable)
		tapButton(t, overlay(t, a), lang.Close)
	}
	if want := slices.Repeat([]string{"https://vb-cable.com"}, 3); !slices.Equal(*opened, want) {
		t.Errorf("the browser opened %q, want %q", *opened, want)
	}
}

// On macOS too, Diagnostics advises against an output that can disappear,
// a Bluetooth device, an AirPlay receiver or a screen, with the same link
// to VB-Cable's site, which has a Mac version, in the picture's blur. The
// Record tab says nothing of it.
func TestDiagnosticsAdviseAgainstAMacOutputThatCanDisappear(t *testing.T) {
	opened := fakeBrowser(t)
	a, m := connectedTestApp(t, defaults())
	a.goos = "darwin"
	// No warning: the checks fit the dialog, so the picture shows every row.
	in := info()
	in.Warnings = nil
	m.SetInfo(in)
	a.win.Resize(fyne.NewSize(920, 900))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	r := a.screens[tabRecord].(*recordScreen)
	for _, c := range []struct {
		o        *proto.PlayerOutput
		found    string
		snapshot string
	}{
		{macAirPods, `Player plays to "Jo's AirPods Pro", a Bluetooth device, which goes away when it turns off or goes out of range.`, "diagnostics-output-macos-bluetooth"},
		{macAirPlay, `Player plays to "Living Room", an AirPlay receiver, which goes away when it sleeps or leaves the network.`, ""},
		{macScreen, `Player plays to "LG UltraFine", a screen's HDMI or DisplayPort output, which goes away when the screen sleeps or is unplugged.`, ""},
	} {
		m.Apply(playsTo(t, c.o))
		a.render()
		if r.outputRow.Visible() {
			t.Fatalf("%s: the Record tab says %q", c.o.Name, r.outputAlert.String())
		}
		all := texts(diagnostics(t, a))
		if !contains(all, lang.CheckOutputCanVanish) || !contains(all, c.found) || !contains(all, lang.KeepRecordingAlways+" ") || contains(all, lang.ShowAgain) {
			t.Fatalf("%s: diagnostics %q", c.o.Name, all)
		}
		l := a.screens[tabLogs].(*logsScreen)
		if img := a.picture(); img == nil || !covered(a, img, l.outputDetail) {
			t.Fatalf("%s: the player output's detail shows in the picture", c.o.Name)
		}
		if c.snapshot != "" {
			snapshot(t, a, c.snapshot)
		}
		tapLink(t, overlay(t, a), lang.VBCable)
		tapButton(t, overlay(t, a), lang.Close)
	}
	if want := slices.Repeat([]string{vbCableURL}, 3); !slices.Equal(*opened, want) {
		t.Errorf("the browser opened %q, want %q", *opened, want)
	}
}

// VB-Cable, a virtual device, and a sound card's speakers never disappear:
// Diagnostics says them among the checks that pass. Nor do a Mac's virtual
// device such as BlackHole, its own speakers or a Thunderbolt audio
// interface, nor any output on Linux, whose recorder says no bus.
func TestDiagnosticsLeaveOutputsThatStayAlone(t *testing.T) {
	for _, c := range []struct {
		goos string
		o    *proto.PlayerOutput
		said string
	}{
		{"windows", cable, "CABLE Input (VB-Audio Virtual Cable) · 48 kHz"},
		{"windows", realtekOutput, "Speakers (Realtek(R) Audio) · 48 kHz"},
		{"darwin", macVirtual, "BlackHole 2ch · 48 kHz"},
		{"darwin", macSpeakers, "MacBook Pro Speakers · 48 kHz"},
		{"darwin", macThunderbolt, "Apollo Twin X · 48 kHz"},
		{"linux", btHeadphones, "Headphones (Bose QC45) · 48 kHz"},
	} {
		a, m := connectedTestApp(t, defaults())
		a.goos = c.goos
		m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
		m.Apply(playsTo(t, c.o))
		a.render()
		all := texts(diagnostics(t, a))
		if !contains(all, lang.CheckPlayerOutput) || !contains(all, c.said) || contains(all, lang.CheckOutputCanVanish) || contains(all, lang.KeepRecordingAlways) {
			t.Errorf("%s, %s: diagnostics %q", c.goos, c.o.Name, all)
		}
	}
}

// Checks sent to the developers say nothing of an output that can
// disappear: the player output check is advice, which is never sent, and
// says no device anyway.
func TestSentChecksSayNothingOfAnOutputThatCanDisappear(t *testing.T) {
	srv := fakesentry.New(t)
	a, m := privacyApp(t, srv, true)
	connect(t, a, m, true)
	a.goos = "windows"
	a.win.Resize(fyne.NewSize(920, 900))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(playsTo(t, usbHeadset))
	in := m.Snapshot().Info
	in.Checks = append(slices.Clone(in.Checks), proto.Check{ID: proto.CheckPlayerHeard, Name: "player heard", Detail: "only silence from the capture while the player played"})
	m.SetInfo(in)
	a.render()
	if all := texts(diagnostics(t, a)); !contains(all, lang.CheckOutputCanVanish) {
		t.Fatalf("diagnostics without the output that can disappear: %q", all)
	}
	tapButton(t, overlay(t, a), lang.SendToDevelopers)
	tapButton(t, overlay(t, a), lang.Send)
	ev := srv.Wait(t, "event", 1)[0]
	for _, word := range []string{"Arctis", "Headset Earphone", string(model.CheckPlayerOutput), "can_vanish", "can disappear", "goes away"} {
		if bytes.Contains(ev.Payload, []byte(word)) {
			t.Errorf("the checks sent say %q: %s", word, ev.Payload)
		}
	}
	if !bytes.Contains(ev.Payload, []byte("player heard")) {
		t.Errorf("the checks sent leave out the player heard check: %s", ev.Payload)
	}
}

// usbChat is a USB headset's chat output, which mixes one channel: the
// Windows recorder records the player in mono from it (#1081, #1082).
var usbChat = &proto.PlayerOutput{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 48000, Kind: "headset", Bus: "usb", Channels: 1}

// monoSaid is the Record tab's banner for usbChat.
const monoSaid = `Player audio goes through "Headset Earphone (Arctis Pro Wireless Chat)" in mono instead of stereo: a sound on one side alone can be lost.`

// monoWarned is a Windows recorder's session whose player plays to usbChat:
// its next track is recorded in mono, which the recorder warns of as a
// capture in low quality.
func monoWarned(t *testing.T, m *model.Model) {
	t.Helper()
	m.SetInfo(windowsInfo(proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", OK: true, Detail: "reads what plays through the media session API"}))
	m.Apply(playsTo(t, usbChat))
	m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-004", Path: `C:\Users\listener\Music\Spytify\M83\Midnight City.flac`, DurationMs: 243000, Bytes: 31_400_000, Tagged: true, TaggedBy: "lastfm"}))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-005", Artist: "M83", Title: "Outro", Album: "Hurry Up, We're Dreaming", LengthMs: 247000, CoverURL: generatedCover(t, 5)},
		Source: &proto.AudioSource{SampleRate: 48000, Channels: 1}}))
	m.Apply(event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -6, RMSDBFS: -18, Channels: []proto.ChannelLevel{{PeakDBFS: -6, RMSDBFS: -18}}}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Msg: "the capture is f32le 48000 Hz 1ch: tracks will sound like a phone call",
		Source: &proto.AudioSource{SampleRate: 48000, Channels: 1}}))
}

// On Windows, an output that mixes one channel is said on the Record tab
// by name: the track is recorded in mono, which the card says, and a sound
// on one side of the stereo can be lost. The banner offers to set it to
// stereo in its sound settings, then another output, or a virtual device
// for lossless sound, with a link to VB-Cable's site, in place of the
// warning of a capture in low quality, and goes once the player plays to a
// stereo output.
func TestAMonoOutputShowsABannerInPlaceOfTheLowQualityWarning(t *testing.T) {
	opened := fakeBrowser(t)
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	feedSession(t, m)
	monoWarned(t, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	want := monoSaid + " Set it to stereo, 48 kHz, in Sound settings if it offers it. Use another output device, or for lossless sound use VB-Cable."
	if !r.outputRow.Visible() || r.outputAlert.String() != want {
		t.Fatalf("the banner shows %v, saying %q; want %q", r.outputRow.Visible(), r.outputAlert.String(), want)
	}
	if r.alertRow.Visible() {
		t.Errorf("the warning of a capture in low quality shows as well: %q", r.alert.String())
	}
	if !r.channels.Visible() || r.channels.text != lang.Mono {
		t.Errorf("the card says %q of the channels, shown %v; want %q", r.channels.text, r.channels.Visible(), lang.Mono)
	}
	snapshot(t, a, "player-output-mono")
	links := visible[*widget.Hyperlink](r.outputAlert)
	if len(links) != 2 || links[0].Text != lang.SoundSettings || links[1].Text != lang.VBCable {
		t.Fatalf("the banner's links: %d", len(links))
	}
	h := links[1]
	test.TapAt(h, fyne.NewPos(h.MinSize().Width/2, h.Size().Height/2))
	if !slices.Equal(*opened, []string{"https://vb-cable.com"}) {
		t.Fatalf("the browser opened %q, want VB-Cable's site", *opened)
	}

	m.Apply(playsTo(t, &proto.PlayerOutput{Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000, Kind: "headphones", Bus: "usb"}))
	a.render()
	if r.outputRow.Visible() {
		t.Fatalf("the banner still says %q with a stereo output", r.outputAlert.String())
	}
	// Until the recorder withdraws it, its own warning shows.
	if !r.alertRow.Visible() {
		t.Error("the warning of a capture in low quality is hidden with no banner in its place")
	}
}

// The player moved from an output of one channel at 44.1 kHz to one of two
// at 48 kHz mid-track: the take in mono ended there, too short to keep,
// and the track plays on. The card says the format captured now beside
// "Playing, not recorded: incomplete", not the take's, and follows the
// player back (#1120).
func TestTheCardSaysTheFormatCapturedAfterAnOutputChange(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	feedSession(t, m)
	chat := &proto.PlayerOutput{Name: usbChat.Name, Rate: 44100, Kind: "headset", Bus: "usb", Channels: 1}
	game := &proto.PlayerOutput{Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000, Kind: "headphones", Bus: "usb", Channels: 2}
	m.SetInfo(windowsInfo(proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", OK: true, Detail: "reads what plays through the media session API"}))
	m.Apply(playsTo(t, chat))
	m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "s-004", Path: `C:\Users\listener\Music\Spytify\M83\Midnight City.flac`, DurationMs: 243000, Bytes: 31_400_000, Tagged: true, TaggedBy: "lastfm"}))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-005", Artist: "M83", Title: "Outro", Album: "Hurry Up, We're Dreaming", LengthMs: 247000, CoverURL: generatedCover(t, 5)},
		Source: &proto.AudioSource{SampleRate: 44100, Channels: 1}}))
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if r.rate.text != "44.1 kHz" || r.channels.text != lang.Mono {
		t.Fatalf("before the change, the card says %q %q", r.rate.text, r.channels.text)
	}

	m.Apply(playsTo(t, game))
	m.Apply(event(t, proto.EventCaptureFormat, proto.CaptureFormatEvent{Source: proto.AudioSource{SampleRate: 48000, Channels: 2}}))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "s-005", Reason: proto.SkipIncomplete}))
	a.render()
	if want := fmt.Sprintf(lang.StateNotRecorded, model.ReasonText(proto.SkipIncomplete)); r.state.text != want {
		t.Errorf("the card says %q, want %q", r.state.text, want)
	}
	if !r.rate.Visible() || r.rate.text != "48 kHz" || !r.channels.Visible() || r.channels.text != lang.Stereo || r.fileRate.Visible() {
		t.Fatalf("after the change, the card says %q %q (file %v), shown %v %v; want 48 kHz, %s", r.rate.text, r.channels.text, r.fileRate.Visible(), r.rate.Visible(), r.channels.Visible(), lang.Stereo)
	}
	if r.outputRow.Visible() {
		t.Errorf("the mono banner still shows: %q", r.outputAlert.String())
	}
	snapshot(t, a, "record-format-after-output-change")

	m.Apply(playsTo(t, chat))
	m.Apply(event(t, proto.EventCaptureFormat, proto.CaptureFormatEvent{Source: proto.AudioSource{SampleRate: 44100, Channels: 1}}))
	a.render()
	if r.rate.text != "44.1 kHz" || r.channels.text != lang.Mono {
		t.Errorf("back on the chat output, the card says %q %q", r.rate.text, r.channels.text)
	}
}

// Diagnostics say a mono output in the player output check, by name in the
// picture's blur, once Don't show this again kept it off the Record tab,
// and offer to show it there again. On Linux, no banner, as for a low rate.
func TestDiagnosticsSayAMonoOutput(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	a.win.Resize(fyne.NewSize(920, 900))
	feedSession(t, m)
	monoWarned(t, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	if !r.outputRow.Visible() || r.outputKind != model.OutputMono || !r.dontShow.Visible() {
		t.Fatalf("the alert shows %v, of kind %v, Don't show this again %v", r.outputRow.Visible(), r.outputKind, r.dontShow.Visible())
	}
	tapText(r.dontShow)
	a.render()
	if r.outputRow.Visible() || r.alertRow.Visible() {
		t.Fatalf("after Don't show this again, the alert shows %v, the warning %v saying %q", r.outputRow.Visible(), r.alertRow.Visible(), r.alert.String())
	}
	if !a.fa.Preferences().Bool("mono-output-hidden") || a.fa.Preferences().Bool("low-rate-output-hidden") {
		t.Error("the choice is not kept for a mono output alone")
	}
	all := texts(diagnostics(t, a))
	if !contains(all, lang.CheckMonoOutput) || !contains(all, monoSaid) || !contains(all, lang.AnotherOutput+" ") || !contains(all, lang.ShowAgain) {
		t.Fatalf("diagnostics without the mono output and %q: %q", lang.ShowAgain, all)
	}
	l := a.screens[tabLogs].(*logsScreen)
	if img := a.picture(); img == nil || !covered(a, img, l.outputDetail) {
		t.Fatal("the player output's detail shows in the picture")
	}
	snapshot(t, a, "diagnostics-player-output-mono")
	tapButton(t, overlay(t, a), lang.Close)

	a.goos = "linux"
	a.fa.Preferences().SetBool("mono-output-hidden", false)
	a.render()
	if r.outputRow.Visible() || !r.alertRow.Visible() {
		t.Errorf("on Linux, the banner shows %v, the recorder's warning %v", r.outputRow.Visible(), r.alertRow.Visible())
	}
}

// soundSet is what the alert of an output under 44.1 kHz or in mono says
// of Windows' Sound settings, where the output is set back to stereo at
// 48 kHz.
const soundSet = "Set it to stereo, 48 kHz, in Sound settings if it offers it."

// chatEndpoint is an endpoint id as the Windows recorder says it.
const chatEndpoint = "{0.0.0.00000000}.{aaaaaaaa-0000-1111-2222-bbbbbbbbbbbb}"

// On Windows, an output under 44.1 kHz or in mono is said with a link to
// its page in Sound settings, by the endpoint id the recorder said, on the
// Record tab's banner and in Diagnostics' player output row: the user sets
// it back to stereo at 48 kHz there, where it can be. The advice to use
// another output or a virtual device follows, for an output that cannot,
// as a headset in a call. The link goes to the shell as a web page does.
func TestAnAlertOfQualityLinksToTheOutputsSoundSettings(t *testing.T) {
	for _, c := range []struct {
		shot   string
		warned func(*testing.T, *model.Model)
		output proto.PlayerOutput
	}{
		{"low-rate", lowRateWarned, *headset},
		{"mono", monoWarned, *usbChat},
	} {
		opened := fakeBrowser(t)
		a, m := connectedTestApp(t, defaults())
		a.goos = "windows"
		a.win.Resize(fyne.NewSize(920, 900))
		feedSession(t, m)
		c.warned(t, m)
		m.SetInfo(windowsInfo(proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", OK: true, Detail: "reads what plays through the media session API"}))
		o := c.output
		o.Endpoint = chatEndpoint
		m.Apply(playsTo(t, &o))
		a.render()
		r := a.screens[tabRecord].(*recordScreen)
		if !r.outputRow.Visible() || !strings.Contains(r.outputAlert.String(), soundSet) {
			t.Fatalf("%s: the banner shows %v, saying %q", c.shot, r.outputRow.Visible(), r.outputAlert.String())
		}
		var links []string
		for _, h := range visible[*widget.Hyperlink](r.outputRow) {
			links = append(links, h.Text)
		}
		if !slices.Equal(links, []string{lang.SoundSettings, lang.VBCable, lang.DontShowAgain}) {
			t.Errorf("%s: the banner's links: %q", c.shot, links)
		}
		snapshot(t, a, "player-output-"+c.shot+"-sound-settings")
		page := "ms-settings:sound-properties?endpointId=" + chatEndpoint
		tapLink(t, r.outputRow, lang.SoundSettings)
		if !slices.Equal(*opened, []string{page}) {
			t.Fatalf("%s: the shell opened %q, want %q", c.shot, *opened, page)
		}

		diagnostics(t, a)
		l := a.screens[tabLogs].(*logsScreen)
		if said := l.outputDetail.String(); !strings.Contains(said, soundSet) {
			t.Fatalf("%s: diagnostics say %q of the output", c.shot, said)
		}
		snapshot(t, a, "diagnostics-player-output-"+c.shot+"-sound-settings")
		tapLink(t, overlay(t, a), lang.SoundSettings)
		if !slices.Equal(*opened, []string{page, page}) {
			t.Fatalf("%s: from diagnostics, the shell opened %q, want %q twice", c.shot, *opened, page)
		}
		tapButton(t, overlay(t, a), lang.Close)
	}
}

// On macOS, an output under 44.1 kHz is said with a link to Audio MIDI
// Setup, the only place that sets an output's rate and channels, which the
// shell opens as it opens a folder: on the banner and in Diagnostics.
func TestAnOutputBelow44kHzOnMacLinksToAudioMIDISetup(t *testing.T) {
	opened := fakeBrowser(t)
	a, m := connectedTestApp(t, defaults())
	a.goos = "darwin"
	a.win.Resize(fyne.NewSize(920, 900))
	feedSession(t, m)
	m.Apply(playsTo(t, &proto.PlayerOutput{Name: macAirPods.Name, Rate: 24000, Bus: "bluetooth"}))
	m.Apply(event(t, proto.EventError, proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Msg: "the capture is 24000 Hz 2ch f32le: tracks will sound like a phone call",
		Source: &proto.AudioSource{SampleRate: 24000, Channels: 2}}))
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	want := `Player audio goes through "Jo's AirPods Pro" at 24 kHz instead of 44.1 kHz. Set it to stereo, 48 kHz, in Audio MIDI Setup if it offers it. ` +
		`To have lossless output audio, use a virtual device like VB-Cable.`
	if !r.outputRow.Visible() || r.outputAlert.String() != want {
		t.Fatalf("the banner shows %v, saying %q; want %q", r.outputRow.Visible(), r.outputAlert.String(), want)
	}
	snapshot(t, a, "player-output-low-rate-audio-midi-setup-macos")
	const app = "/System/Applications/Utilities/Audio MIDI Setup.app"
	tapLink(t, r.outputRow, lang.AudioMIDISetup)
	if !slices.Equal(*opened, []string{app}) {
		t.Fatalf("the shell opened %q, want %q", *opened, app)
	}
	diagnostics(t, a)
	tapLink(t, overlay(t, a), lang.AudioMIDISetup)
	if !slices.Equal(*opened, []string{app, app}) {
		t.Fatalf("from diagnostics, the shell opened %q, want %q twice", *opened, app)
	}
}
