package model

import (
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/pkg/proto"
)

// A rate is said in kHz with a decimal only where it needs one.
func TestARateIsSaidInKHz(t *testing.T) {
	for rate, want := range map[int]string{16000: "16 kHz", 22050: "22.1 kHz", 44100: "44.1 kHz", 48000: "48 kHz", 88200: "88.2 kHz", 96000: "96 kHz"} {
		if got := KHz(rate); got != want {
			t.Errorf("KHz(%d) = %q, want %q", rate, got, want)
		}
	}
}

// The app bar says the output device's name and rate, and that it is the
// default output while the player had no audio session yet.
func TestTheOutputIsSaidByNameAndRate(t *testing.T) {
	for o, want := range map[proto.PlayerOutput]string{
		{Name: "Arctis Pro Wireless Game", Rate: 48000}:            "Arctis Pro Wireless Game · 48 kHz",
		{Name: "Speakers", Rate: 44100, Default: true}:             "Speakers · 44.1 kHz (default output)",
		{Name: "Headset (Hands-Free)", Rate: 16000}:                "Headset (Hands-Free) · 16 kHz",
		{Name: "Headset (Hands-Free)", Rate: 16000, Default: true}: "Headset (Hands-Free) · 16 kHz (default output)",
	} {
		if got := OutputText(o); got != want {
			t.Errorf("OutputText(%+v) = %q, want %q", o, got, want)
		}
	}
}

// On Windows and macOS, only an output device below 44.1 kHz lowers the
// quality: not at 44.1 kHz, at 48 kHz or more, nor while none is known.
func TestOnlyAnOutputBelow44kHzLowersTheQuality(t *testing.T) {
	for _, goos := range []string{"windows", "darwin"} {
		for rate, want := range map[int]bool{8000: true, 16000: true, 24000: true, 32000: true, 44099: true, 44100: false, 48000: false, 96000: false, 0: false} {
			if got := LowRate(&proto.PlayerOutput{Name: "Headset", Rate: rate}, goos); got != want {
				t.Errorf("%s: LowRate at %d Hz = %v, want %v", goos, rate, got, want)
			}
		}
		if LowRate(nil, goos) {
			t.Errorf("%s: an output not known lowers the quality", goos)
		}
	}
}

// Linux has no banner: PipeWire already has a virtual output for the player.
func TestNoOutputLowersTheQualityOnLinux(t *testing.T) {
	for _, rate := range []int{8000, 16000, 44099} {
		if LowRate(&proto.PlayerOutput{Name: "Headset", Rate: rate}, "linux") {
			t.Errorf("on Linux, an output at %d Hz lowers the quality", rate)
		}
	}
}

// The banner names the player and the device and says its rate against
// 44.1 kHz, then offers a virtual device.
func TestTheBannerOffersAVirtualDevice(t *testing.T) {
	o := proto.PlayerOutput{Name: "Headset (Hands-Free)", Rate: 16000}
	const said = `Player audio goes through "Headset (Hands-Free)" at 16 kHz instead of 44.1 kHz.`
	if found := LowRateText(o, "Player"); found != said {
		t.Errorf("the banner says %q, want %q", found, said)
	}
	if lang.VirtualDevice+" "+lang.VBCable+"." != "To have lossless output audio, use a virtual device like VB-Cable." {
		t.Errorf("the advice reads %q", lang.VirtualDevice+" "+lang.VBCable+".")
	}
}

// target.state says the output while a session records; one without says
// it is no longer known, and the player's state goes on.
func TestTargetStateKeepsTheOutputItSays(t *testing.T) {
	m := New()
	own := &proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}
	m.Apply(ev(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 7, Output: own}))
	if s := m.Snapshot(); !s.Target.Running || s.Target.Output == nil || *s.Target.Output != *own {
		t.Fatalf("target %+v, want the player running on %+v", s.Target, *own)
	}
	m.Apply(ev(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 7}))
	if s := m.Snapshot(); !s.Target.Running || s.Target.PID != 7 || s.Target.Output != nil {
		t.Fatalf("target %+v, want the player running, its output no longer known", s.Target)
	}
}

// The recorder records from the default output when the player plays to
// no output that is on: while only silence is heard, on Windows, that is
// said, rather than a low rate. Never with sound, on another system, or
// while the player plays to its own output.
func TestNoOutputIsSaidOnlyOnWindowsWhileOnlySilenceIsHeard(t *testing.T) {
	def := &proto.PlayerOutput{Name: "Speakers", Rate: 16000, Default: true}
	own := &proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}
	for _, c := range []struct {
		o      *proto.PlayerOutput
		silent bool
		goos   string
		want   OutputAlert
	}{
		{def, true, "windows", OutputNone},
		{def, false, "windows", OutputLowRate},
		{def, true, "darwin", OutputLowRate},
		{def, true, "linux", OutputFine},
		{own, true, "windows", OutputFine},
		{nil, true, "windows", OutputFine},
	} {
		if got := OutputAlertOf(c.o, c.silent, c.goos); got != c.want {
			t.Errorf("OutputAlertOf(%+v, silent %v, %s) = %v, want %v", c.o, c.silent, c.goos, got, c.want)
		}
	}
}

// No output names the output the player last played to, which went, or
// the default one when it played to none before. Either then says to bring
// the player back from another device, as it may play on the account's
// phone (#802), and to use a virtual device.
func TestNoOutputNamesWhereThePlayerPlayed(t *testing.T) {
	const other = ` If Player says it plays on another device, such as your phone or a TV, choose this computer in its list of devices.`
	def := proto.PlayerOutput{Name: "Speakers", Rate: 48000, Default: true}
	found, advice := AlertText(OutputNone, def, "Arctis Pro Wireless Game", "Player")
	if want := `Spytify hears nothing: Player plays to no output that is on. "Arctis Pro Wireless Game", where it played, may be asleep or disconnected.` + other; found != want {
		t.Errorf("found %q, want %q", found, want)
	}
	if advice != lang.KeepRecording {
		t.Errorf("advice %q", advice)
	}
	for _, playedTo := range []string{"", "Speakers"} {
		if found, _ := AlertText(OutputNone, def, playedTo, "Player"); found != `Spytify hears nothing: Player plays to no output that is on, not even "Speakers", the default one.`+other {
			t.Errorf("played to %q: found %q", playedTo, found)
		}
	}
	if found, advice := AlertText(OutputLowRate, proto.PlayerOutput{Name: "Headset", Rate: 16000}, "", "Player"); found != `Player audio goes through "Headset" at 16 kHz instead of 44.1 kHz.` || advice != lang.VirtualDevice {
		t.Errorf("low rate: %q, %q", found, advice)
	}
}

// The player output check is advice, which is never sent, and names no
// device anyway: its name, detail and args say the rate and what is wrong.
// Diagnostics names it after what is wrong.
func TestThePlayerOutputCheckNamesNoDevice(t *testing.T) {
	if _, ok := OutputCheck(nil, true, "windows"); ok {
		t.Error("a check with no output said yet")
	}
	for _, c := range []struct {
		o      proto.PlayerOutput
		silent bool
		ok     bool
		alert  OutputAlert
		name   string
	}{
		{proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}, false, true, OutputFine, lang.CheckPlayerOutput},
		{proto.PlayerOutput{Name: "Headset (Hands-Free)", Rate: 16000}, false, false, OutputLowRate, lang.CheckLowRateOutput},
		{proto.PlayerOutput{Name: "Speakers (Realtek)", Rate: 48000, Default: true}, true, false, OutputNone, lang.CheckNoOutput},
	} {
		check, ok := OutputCheck(&c.o, c.silent, "windows")
		if !ok || check.ID != CheckPlayerOutput || check.OK != c.ok || !check.Advice || OutputCheckAlert(check) != c.alert || CheckName(check) != c.name {
			t.Errorf("%+v: check %+v, alert %v, named %q", c.o, check, OutputCheckAlert(check), CheckName(check))
		}
		said := check.Name + check.Detail + strings.Join(check.Args, " ")
		for _, word := range strings.Fields(c.o.Name) {
			if strings.Contains(said, word) {
				t.Errorf("the check says %q of the device %q: %+v", word, c.o.Name, check)
			}
		}
	}
}

// The model keeps the last output said once the session ended, and the
// last the player played to that was its own, not the default one.
func TestTheLastOutputIsKept(t *testing.T) {
	m := New()
	own := &proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}
	def := &proto.PlayerOutput{Name: "Speakers", Rate: 48000, Default: true}
	m.Apply(ev(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, Output: own}))
	m.Apply(ev(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, Output: def}))
	m.Apply(ev(t, proto.EventTargetState, proto.TargetStateEvent{Running: true}))
	s := m.Snapshot()
	if s.Target.Output != nil || s.LastOutput == nil || *s.LastOutput != *def || s.PlayedTo != own.Name {
		t.Errorf("output %+v, last %+v, played to %q", s.Target.Output, s.LastOutput, s.PlayedTo)
	}
}
