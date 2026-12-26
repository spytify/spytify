package model

import (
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

// Only an output device below 44.1 kHz lowers the quality: not at 44.1 kHz,
// at 48 kHz or more, nor while none is known.
func TestOnlyAnOutputBelow44kHzLowersTheQuality(t *testing.T) {
	for rate, want := range map[int]bool{8000: true, 16000: true, 24000: true, 32000: true, 44099: true, 44100: false, 48000: false, 96000: false, 0: false} {
		if got := LowRate(&proto.PlayerOutput{Name: "Headset", Rate: rate}); got != want {
			t.Errorf("LowRate at %d Hz = %v, want %v", rate, got, want)
		}
	}
	if LowRate(nil) {
		t.Error("an output not known lowers the quality")
	}
}

// The banner names the player and the device and says its rate against
// 44.1 kHz, then offers a virtual device on Windows and macOS: VB-Cable has
// none for Linux.
func TestTheBannerOffersAVirtualDeviceButOnLinux(t *testing.T) {
	o := proto.PlayerOutput{Name: "Headset (Hands-Free)", Rate: 16000}
	const said = `Player audio goes through "Headset (Hands-Free)" at 16 kHz instead of 44.1 kHz.`
	for goos, advice := range map[string]string{"windows": lang.VirtualDevice, "darwin": lang.VirtualDevice, "linux": ""} {
		found, gotAdvice := LowRateText(o, "Player", goos)
		if found != said || gotAdvice != advice {
			t.Errorf("%s: %q, advice %q; want %q, advice %q", goos, found, gotAdvice, said, advice)
		}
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
