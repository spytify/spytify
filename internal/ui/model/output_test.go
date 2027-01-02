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

// An alert of quality, a low rate or one channel, offers where to set the
// output back to stereo at 48 kHz, where it can be: on Windows, its page in
// Sound settings by its endpoint id, or the Sound page, which lists the
// outputs, while that id is not known or has another shape; on macOS, Audio
// MIDI Setup. Never an alert of no output or of an output that can
// disappear, and never on Linux, where the player plays to its own sink.
func TestAnAlertOfQualityOffersTheOutputsSoundSettings(t *testing.T) {
	const id = "{0.0.0.00000000}.{aaaaaaaa-0000-1111-2222-bbbbbbbbbbbb}"
	const device, midi = "ms-settings:sound-properties?endpointId=" + id, "/System/Applications/Utilities/Audio MIDI Setup.app"
	o := proto.PlayerOutput{Name: "Headset (Hands-Free)", Rate: 16000, Channels: 1, Endpoint: id}
	unknown, odd := o, o
	unknown.Endpoint = ""
	odd.Endpoint = `C:\Windows\System32\calc.exe`
	for _, c := range []struct {
		alert        OutputAlert
		o            proto.PlayerOutput
		goos         string
		link, target string
	}{
		{OutputLowRate, o, "windows", lang.SoundSettings, device},
		{OutputMono, o, "windows", lang.SoundSettings, device},
		{OutputLowRate, unknown, "windows", lang.SoundSettings, "ms-settings:sound"},
		{OutputMono, odd, "windows", lang.SoundSettings, "ms-settings:sound"},
		{OutputLowRate, o, "darwin", lang.AudioMIDISetup, midi},
		{OutputMono, o, "darwin", lang.AudioMIDISetup, midi},
		{OutputLowRate, o, "linux", "", ""},
		{OutputMono, o, "linux", "", ""},
		{OutputNone, o, "windows", "", ""},
		{OutputCanVanish, o, "windows", "", ""},
		{OutputCanVanish, o, "darwin", "", ""},
		{OutputFine, o, "windows", "", ""},
	} {
		if link, target := SoundSettings(c.alert, c.o, c.goos); link != c.link || target != c.target {
			t.Errorf("%s, alert %v, endpoint %q: link %q to %q, want %q to %q", c.goos, c.alert, c.o.Endpoint, link, target, c.link, c.target)
		}
	}
	for link, want := range map[string]string{
		lang.SoundSettings:  "Set it to stereo, 48 kHz, in Sound settings if it offers it.",
		lang.AudioMIDISetup: "Set it to stereo, 48 kHz, in Audio MIDI Setup if it offers it.",
	} {
		if said := lang.SetStereo + " " + link + " " + lang.IfItOffersIt; said != want {
			t.Errorf("the advice reads %q, want %q", said, want)
		}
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
		goos   string
	}{
		{proto.PlayerOutput{Name: "Arctis Pro Wireless Game", Rate: 48000}, false, true, OutputFine, lang.CheckPlayerOutput, "windows"},
		{proto.PlayerOutput{Name: "Headset (Hands-Free)", Rate: 16000}, false, false, OutputLowRate, lang.CheckLowRateOutput, "windows"},
		{proto.PlayerOutput{Name: "Speakers (Realtek)", Rate: 48000, Default: true}, true, false, OutputNone, lang.CheckNoOutput, "windows"},
		{proto.PlayerOutput{Name: "Arctis Pro Wireless Chat", Rate: 48000, Kind: "headset", Bus: "usb"}, false, false, OutputCanVanish, lang.CheckOutputCanVanish, "windows"},
		{proto.PlayerOutput{Name: "Bose QC45", Rate: 48000, Kind: "headphones", Bus: "bluetooth"}, false, false, OutputCanVanish, lang.CheckOutputCanVanish, "windows"},
		{proto.PlayerOutput{Name: "LG ULTRAGEAR", Rate: 48000, Kind: "display", Bus: "hdaudio"}, false, false, OutputCanVanish, lang.CheckOutputCanVanish, "windows"},
		{proto.PlayerOutput{Name: "Jo's AirPods Pro", Rate: 48000, Bus: "bluetooth"}, false, false, OutputCanVanish, lang.CheckOutputCanVanish, "darwin"},
		{proto.PlayerOutput{Name: "Living Room", Rate: 44100, Bus: "airplay"}, false, false, OutputCanVanish, lang.CheckOutputCanVanish, "darwin"},
		{proto.PlayerOutput{Name: "LG UltraFine", Rate: 48000, Kind: "display", Bus: "displayport"}, false, false, OutputCanVanish, lang.CheckOutputCanVanish, "darwin"},
		{proto.PlayerOutput{Name: "MacBook Pro Speakers", Rate: 48000, Bus: "builtin"}, false, true, OutputFine, lang.CheckPlayerOutput, "darwin"},
	} {
		check, ok := OutputCheck(&c.o, c.silent, c.goos)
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

// On Windows, Diagnostics advises against an output that can disappear: a
// USB or Bluetooth device, or a screen's output on any bus but a virtual
// one. Never a virtual device such as VB-Cable, on the root or software
// bus, whatever its kind, nor a sound card's speakers, line out or
// headphone jack, nor an output whose kind and bus are not known. Linux
// says neither.
func TestOnlyAnOutputThatCanDisappearGetsTheAdvice(t *testing.T) {
	for _, c := range []struct {
		kind, bus string
		want      bool
	}{
		{"headset", "usb", true},
		{"headphones", "usb", true},
		{"speakers", "usb", true},
		{"unknown", "usb", true},
		{"headphones", "bluetooth", true},
		{"headset", "bluetooth", true},
		{"display", "hdaudio", true},
		{"display", "intelaudio", true},
		{"display", "", true},
		{"display", "usb", true},
		{"display", "root", false},
		{"display", "swd", false},
		{"speakers", "root", false},
		{"line", "swd", false},
		{"speakers", "hdaudio", false},
		{"line", "hdaudio", false},
		{"headphones", "hdaudio", false},
		{"speakers", "intelaudio", false},
		{"digital", "hdaudio", false},
		{"", "", false},
	} {
		o := &proto.PlayerOutput{Name: "Output", Rate: 48000, Kind: c.kind, Bus: c.bus}
		if got := CanVanish(o, "windows"); got != c.want {
			t.Errorf("CanVanish(%s on %q) = %v, want %v", c.kind, c.bus, got, c.want)
		}
		if CanVanish(o, "linux") {
			t.Errorf("linux: CanVanish(%s on %q)", c.kind, c.bus)
		}
	}
	if CanVanish(nil, "windows") || CanVanish(nil, "darwin") {
		t.Error("an output not known can disappear")
	}
}

// On macOS, Diagnostics advises against an output that can disappear by its
// transport type alone: a Bluetooth, USB, HDMI or DisplayPort device, or an
// AirPlay receiver. Never a virtual device such as VB-Cable or BlackHole,
// the Mac's own speakers, an aggregate device or a Thunderbolt one, nor an
// output whose transport is not known. Linux says no bus.
func TestOnlyAMacOutputThatCanDisappearGetsTheAdvice(t *testing.T) {
	for _, c := range []struct {
		kind, bus string
		want      bool
	}{
		{"", "bluetooth", true},
		{"", "usb", true},
		{"display", "hdmi", true},
		{"display", "displayport", true},
		{"", "hdmi", true},
		{"", "airplay", true},
		{"", "builtin", false},
		{"", "virtual", false},
		{"", "aggregate", false},
		{"", "thunderbolt", false},
		{"display", "", false},
		{"display", "thunderbolt", false},
		{"", "hdaudio", false},
		{"", "", false},
	} {
		o := &proto.PlayerOutput{Name: "Output", Rate: 48000, Kind: c.kind, Bus: c.bus}
		if got := CanVanish(o, "darwin"); got != c.want {
			t.Errorf("CanVanish(%q on %q) = %v, want %v", c.kind, c.bus, got, c.want)
		}
		if CanVanish(o, "linux") {
			t.Errorf("linux: CanVanish(%q on %q)", c.kind, c.bus)
		}
	}
}

// The advice says what the output is and when it goes, by its kind and
// bus, then offers a virtual device.
func TestTheAdviceSaysWhenTheOutputGoes(t *testing.T) {
	for o, want := range map[proto.PlayerOutput]string{
		{Name: "Arctis Pro Wireless Chat", Kind: "headset", Bus: "usb"}:    `Player plays to "Arctis Pro Wireless Chat", a USB headset, which goes away when it is unplugged or turned off.`,
		{Name: "Arctis Pro Wireless Game", Kind: "headphones", Bus: "usb"}: `Player plays to "Arctis Pro Wireless Game", USB headphones, which go away when they are unplugged or turned off.`,
		{Name: "Desk Pods", Kind: "speakers", Bus: "usb"}:                  `Player plays to "Desk Pods", USB speakers, which go away when they are unplugged or turned off.`,
		{Name: "Dock", Kind: "digital", Bus: "usb"}:                        `Player plays to "Dock", a USB device, which goes away when it is unplugged or turned off.`,
		{Name: "Bose QC45", Kind: "headphones", Bus: "bluetooth"}:          `Player plays to "Bose QC45", Bluetooth headphones, which go away when they turn off or go out of range.`,
		{Name: "Bose QC45 Hands-Free", Kind: "headset", Bus: "bluetooth"}:  `Player plays to "Bose QC45 Hands-Free", a Bluetooth headset, which goes away when it turns off or goes out of range.`,
		{Name: "Soundbar", Kind: "speakers", Bus: "bluetooth"}:             `Player plays to "Soundbar", Bluetooth speakers, which go away when they turn off or go out of range.`,
		{Name: "LG ULTRAGEAR", Kind: "display", Bus: "hdaudio"}:            `Player plays to "LG ULTRAGEAR", a screen's HDMI or DisplayPort output, which goes away when the screen sleeps or is unplugged.`,
		// macOS says the bus alone, and display for a screen.
		{Name: "Jo's AirPods Pro", Bus: "bluetooth"}:                `Player plays to "Jo's AirPods Pro", a Bluetooth device, which goes away when it turns off or goes out of range.`,
		{Name: "USB Audio CODEC", Bus: "usb"}:                       `Player plays to "USB Audio CODEC", a USB device, which goes away when it is unplugged or turned off.`,
		{Name: "DELL U2723QE", Kind: "display", Bus: "hdmi"}:        `Player plays to "DELL U2723QE", a screen's HDMI or DisplayPort output, which goes away when the screen sleeps or is unplugged.`,
		{Name: "LG UltraFine", Kind: "display", Bus: "displayport"}: `Player plays to "LG UltraFine", a screen's HDMI or DisplayPort output, which goes away when the screen sleeps or is unplugged.`,
		{Name: "Living Room", Bus: "airplay"}:                       `Player plays to "Living Room", an AirPlay receiver, which goes away when it sleeps or leaves the network.`,
	} {
		found, advice := AlertText(OutputCanVanish, o, "", "Player")
		if found != want || advice != lang.KeepRecordingAlways {
			t.Errorf("%+v: %q, %q; want %q", o, found, advice, want)
		}
	}
	if lang.KeepRecordingAlways+" "+lang.VBCable+"." != "To keep recording, use a virtual device like VB-Cable." {
		t.Errorf("the advice reads %q", lang.KeepRecordingAlways+" "+lang.VBCable+".")
	}
}

// An output that can disappear is said in Diagnostics only, after what is
// more urgent: no output while only silence is heard, then a low rate. The
// Record tab's alert never says it.
func TestAnOutputThatCanDisappearComesLast(t *testing.T) {
	for _, c := range []struct {
		o      proto.PlayerOutput
		silent bool
		want   OutputAlert
		goos   string
	}{
		{proto.PlayerOutput{Name: "Arctis", Rate: 48000, Kind: "headset", Bus: "usb"}, false, OutputCanVanish, "windows"},
		{proto.PlayerOutput{Name: "Arctis", Rate: 48000, Kind: "headset", Bus: "usb"}, true, OutputCanVanish, "windows"},
		{proto.PlayerOutput{Name: "Bose", Rate: 16000, Kind: "headset", Bus: "bluetooth"}, false, OutputLowRate, "windows"},
		{proto.PlayerOutput{Name: "Arctis", Rate: 48000, Default: true, Kind: "headset", Bus: "usb"}, true, OutputNone, "windows"},
		{proto.PlayerOutput{Name: "Arctis", Rate: 48000, Default: true, Kind: "headset", Bus: "usb"}, false, OutputCanVanish, "windows"},
		// On macOS, a low rate comes first; no output is never said.
		{proto.PlayerOutput{Name: "AirPods", Rate: 48000, Bus: "bluetooth"}, false, OutputCanVanish, "darwin"},
		{proto.PlayerOutput{Name: "AirPods", Rate: 24000, Bus: "bluetooth"}, false, OutputLowRate, "darwin"},
		{proto.PlayerOutput{Name: "Living Room", Rate: 44100, Default: true, Bus: "airplay"}, true, OutputCanVanish, "darwin"},
	} {
		check, _ := OutputCheck(&c.o, c.silent, c.goos)
		if got := OutputCheckAlert(check); got != c.want {
			t.Errorf("%+v, silent %v: the check says %v, want %v", c.o, c.silent, got, c.want)
		}
		if got := OutputAlertOf(&c.o, c.silent, c.goos); got == OutputCanVanish {
			t.Errorf("%+v, silent %v: the Record tab says it can disappear", c.o, c.silent)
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

// On Windows, an output that mixes one channel, which the recorder says, is
// one the player is recorded from in mono (#1081, #1082); a stereo one, one not
// known, and any output on Linux are not.
func TestAnOutputOfOneChannelIsSaidMono(t *testing.T) {
	chat := &proto.PlayerOutput{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 48000, Kind: "headset", Bus: "usb", Channels: 1}
	game := &proto.PlayerOutput{Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000, Kind: "headphones", Bus: "usb"}
	for _, c := range []struct {
		o    *proto.PlayerOutput
		goos string
		want OutputAlert
	}{
		{chat, "windows", OutputMono},
		{game, "windows", OutputFine},
		{nil, "windows", OutputFine},
		{chat, "linux", OutputFine},
	} {
		if got := OutputAlertOf(c.o, false, c.goos); got != c.want {
			t.Errorf("%s, %+v: alert %v, want %v", c.goos, c.o, got, c.want)
		}
	}
	// A Bluetooth headset in a call has one channel at 16 kHz: its rate
	// says more. While only silence is heard, no output comes first.
	call := &proto.PlayerOutput{Name: "Headset (Bose QC45 Hands-Free)", Rate: 16000, Kind: "headset", Bus: "bluetooth", Channels: 1}
	if got := OutputAlertOf(call, false, "windows"); got != OutputLowRate {
		t.Errorf("a headset in a call: alert %v, want the low rate's", got)
	}
	byDefault := *chat
	byDefault.Default = true
	if got := OutputAlertOf(&byDefault, true, "windows"); got != OutputNone {
		t.Errorf("no output while only silence is heard: alert %v, want no output's", got)
	}
}

// The banner names the player and the device, says the tracks are recorded
// in mono and what can be lost, then offers another output, or a virtual
// device for lossless sound. The player output check says it as advice,
// naming no device.
func TestAMonoOutputOffersAnotherOutputOrAVirtualDevice(t *testing.T) {
	o := proto.PlayerOutput{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 48000, Kind: "headset", Bus: "usb", Channels: 1}
	found, advice := AlertText(OutputMono, o, "", "Player")
	const said = `Player audio goes through "Headset Earphone (Arctis Pro Wireless Chat)" in mono instead of stereo: a sound on one side alone can be lost.`
	if found != said {
		t.Errorf("the banner says %q, want %q", found, said)
	}
	if advice+" "+lang.VBCable+"." != "Use another output device, or for lossless sound use VB-Cable." {
		t.Errorf("the advice reads %q", advice+" "+lang.VBCable+".")
	}
	check, ok := OutputCheck(&o, false, "windows")
	if !ok || check.OK || !check.Advice || OutputCheckAlert(check) != OutputMono || CheckName(check) != lang.CheckMonoOutput ||
		check.Detail != "the player's output mixes one channel: it is recorded in mono" || strings.Join(check.Args, " ") != "48000 mono" {
		t.Errorf("check %+v, alert %v, named %q", check, OutputCheckAlert(check), CheckName(check))
	}
	for _, word := range strings.Fields(o.Name) {
		if strings.Contains(check.Name+check.Detail+strings.Join(check.Args, " "), word) {
			t.Errorf("the check says %q of the device: %+v", word, check)
		}
	}
}
