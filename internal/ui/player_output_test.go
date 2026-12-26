package ui

import (
	"bytes"
	"fmt"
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
// Record tab by name, with a link to a virtual device's site, in place of
// the warning of a capture in low quality. It follows the device: it goes
// once the player plays to one at 48 kHz again.
func TestAnOutputBelow44kHzShowsABannerWithALink(t *testing.T) {
	opened := fakeBrowser(t)
	a, m := connectedTestApp(t, defaults())
	a.goos = "windows"
	feedSession(t, m)
	lowRateWarned(t, m)
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	want := `Player audio goes through "Headset (Hands-Free)" at 16 kHz instead of 44.1 kHz. To have lossless output audio, use a virtual device like VB-Cable.`
	if !r.outputRow.Visible() || r.outputAlert.String() != want {
		t.Fatalf("the banner shows %v, saying %q; want %q", r.outputRow.Visible(), r.outputAlert.String(), want)
	}
	if r.alertRow.Visible() {
		t.Errorf("the warning of a capture in low quality shows as well: %q", r.alert.String())
	}
	links := visible[*widget.Hyperlink](r.outputAlert)
	if len(links) != 1 || links[0].Text != "VB-Cable" {
		t.Fatalf("the banner's links: %d", len(links))
	}
	snapshot(t, a, "player-output-low-rate")
	// A Hyperlink in a rich text spans the line: only its text is tapped.
	h := links[0]
	test.TapAt(h, fyne.NewPos(h.MinSize().Width/2, h.Size().Height/2))
	if !slices.Equal(*opened, []string{"https://vb-cable.com"}) {
		t.Fatalf("the browser opened %q, want VB-Cable's site", *opened)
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
// it did.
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
	in := m.Snapshot().Info
	in.Checks = append(slices.Clone(in.Checks), proto.Check{ID: proto.CheckPlayerHeard, Name: "player heard", Detail: "only silence from the capture while the player played"})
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
// and offers a virtual device, which never sleeps. It goes when sound
// comes back.
func TestNoOutputSaysWhereThePlayerPlayed(t *testing.T) {
	a, m := connectedTestApp(t, defaults())
	feedSession(t, m)
	noOutput(t, a, m, "windows")
	r := a.screens[tabRecord].(*recordScreen)
	want := `Spytify hears nothing: Player plays to no output that is on. "Arctis Pro Wireless Game", where it played, may be asleep or disconnected. ` +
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

// Don't show this again, at the alert's bottom right, keeps that kind of
// alert off the Record tab, and the recorder's warning it replaced:
// Diagnostics still says it, with a link that shows it there again. Other
// kinds still show.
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
	// At the bottom right: under the text, its right edge on the text's,
	// the panel's padding under it.
	d := a.fa.Driver()
	link := d.AbsolutePositionForObject(r.dontShow).Add(r.dontShow.Size())
	text := d.AbsolutePositionForObject(r.outputAlert).Add(r.outputAlert.Size())
	panel := d.AbsolutePositionForObject(r.outputRow).Add(r.outputRow.Size())
	if link.Y-r.dontShow.Size().Height < text.Y || link.X < text.X-1 || link.X > text.X+1 || panel.Y-link.Y > 3*theme.Padding() {
		t.Errorf("Don't show this again ends at %v, the text at %v, the panel at %v", link, text, panel)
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
