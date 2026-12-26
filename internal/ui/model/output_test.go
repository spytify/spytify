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
