package ui

import (
	"bytes"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/telemetry/fakesentry"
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
	if !r.lowRateRow.Visible() || r.lowRate.String() != want {
		t.Fatalf("the banner shows %v, saying %q; want %q", r.lowRateRow.Visible(), r.lowRate.String(), want)
	}
	if r.alertRow.Visible() {
		t.Errorf("the warning of a capture in low quality shows as well: %q", r.alert.String())
	}
	links := visible[*widget.Hyperlink](r.lowRate)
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
	if r.lowRateRow.Visible() {
		t.Fatalf("the banner still says %q with the output at 48 kHz", r.lowRate.String())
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
	if r.lowRateRow.Visible() {
		t.Fatalf("the banner says %q on Linux", r.lowRate.String())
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
		if r.lowRateRow.Visible() || !a.device.Visible() {
			t.Errorf("at %d Hz: banner %v saying %q, the bar saying the output %v", rate, r.lowRateRow.Visible(), r.lowRate.String(), a.device.Visible())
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
	if !a.device.Visible() || !r.lowRateRow.Visible() {
		t.Fatalf("the bar shows the output %v, the banner %v", a.device.Visible(), r.lowRateRow.Visible())
	}
	img := a.picture()
	if img == nil {
		t.Fatal("no picture of the window")
	}
	if !covered(a, img, a.device) {
		t.Error("the bar's output device shows in the picture")
	}
	if !covered(a, img, r.lowRate) {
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
