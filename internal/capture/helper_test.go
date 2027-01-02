//go:build darwin || windows

package capture

import (
	"errors"
	"io/fs"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The output device's name, which the user chose, leaves the helper's
// stderr lines kept for its health; the rest of each line stays.
func TestTheHelpersLinesLoseTheDevicesName(t *testing.T) {
	for line, want := range map[string]string{
		"recording 4242 at 48000 Hz, the mix rate of Speakers (Jo's Headset)":                        "recording 4242 at 48000 Hz, the mix rate of a device",
		"recording 4242 at 48000 Hz, the mix rate of Speakers (Jo's Headset), the default output":    "recording 4242 at 48000 Hz, the mix rate of a device, the default output",
		"Speakers (Jo's Headset) now mixes at 44100 Hz":                                              "a device now mixes at 44100 Hz",
		"tapping player[101], player Helper[102] on Jo's AirPods at 48000 Hz (tap reports 48000 Hz)": "tapping player[101], player Helper[102] on a device at 48000 Hz (tap reports 48000 Hz)",
		"process 4242 has no audio session yet":                                                      "process 4242 has no audio session yet",
		"recording 4242 at 48000 Hz: no output device gives its mix rate (0x88890004)":               "recording 4242 at 48000 Hz: no output device gives its mix rate (0x88890004)",
		// The output's kind and bus name no device: they stay.
		"the output is a headset, active, over USB":                         "the output is a headset, active, over USB",
		"the output is a display (HDMI or DisplayPort), active, on HDAUDIO": "the output is a display (HDMI or DisplayPort), active, on HDAUDIO",
		// Nor do the channels it mixes.
		"the output mixes 1 channel: recording in mono":    "the output mixes 1 channel: recording in mono",
		"the output mixes 2 channels: recording in stereo": "the output mixes 2 channels: recording in stereo",
		// Nor does macOS's transport type, which ends the tap line.
		"tapping player[101] on Jo's AirPods at 48000 Hz (tap reports 48000 Hz), transport blue":               "tapping player[101] on a device at 48000 Hz (tap reports 48000 Hz), transport blue",
		"tapping player[101] on LG UltraFine, transport usb at 48000 Hz (tap reports 48000 Hz), transport usb": "tapping player[101] on a device at 48000 Hz (tap reports 48000 Hz), transport usb",
	} {
		if got := deviceless(line); got != want {
			t.Errorf("deviceless(%q) = %q, want %q", line, got, want)
		}
	}
}

// The output device a recording comes from is read from the lines that say
// it: the Windows helper's mix rate line, the default output's while the
// player has no audio session, and macOS's tap line. A recording from no
// known output says none; other lines say nothing of it.
func TestTheHelpersOutputLine(t *testing.T) {
	for line, want := range map[string]Output{
		"recording 4242 at 48000 Hz, the mix rate of Headphones (Arctis Pro Wireless Game)":          {Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000},
		"recording 4242 at 16000 Hz, the mix rate of Headset (Hands-Free), the default output":       {Name: "Headset (Hands-Free)", Rate: 16000, Default: true},
		"recording 4242 at 44100 Hz, the mix rate of Studio at 96 kHz":                               {Name: "Studio at 96 kHz", Rate: 44100},
		"tapping player[101], player Helper[102] on Jo's AirPods at 24000 Hz (tap reports 24000 Hz)": {Name: "Jo's AirPods", Rate: 24000},
		"recording 4242 at 48000 Hz: no output device gives its mix rate (0x88890004)":               {},
		"recording 4242 at 32000 Hz, as --rate asks":                                                 {},
		"recording 4242 at 48000 Hz, the mix rate of ":                                               {},
		"tapping player[101] on no output device at 48000 Hz (tap reports 48000 Hz)":                 {},
		// macOS's tap line ends with the device's transport type, which
		// says its bus, and a display's kind.
		"tapping player[101], player Helper[102] on Jo's AirPods at 24000 Hz (tap reports 24000 Hz), transport blue": {Name: "Jo's AirPods", Rate: 24000, Bus: "bluetooth"},
		"tapping player[101] on LG UltraFine at 48000 Hz (tap reports 48000 Hz), transport dprt":                     {Name: "LG UltraFine", Rate: 48000, Kind: "display", Bus: "displayport"},
		"tapping player[101] on Studio, transport usb at 44100 Hz (tap reports 44100 Hz), transport bltn":            {Name: "Studio, transport usb", Rate: 44100, Bus: "builtin"},
		"tapping player[101] on Firewire Box at 48000 Hz (tap reports 48000 Hz), transport 1394":                     {Name: "Firewire Box", Rate: 48000},
		"tapping player[101] on no output device at 48000 Hz (tap reports 48000 Hz), transport usb":                  {},
	} {
		if got, ok := outputLine(line); !ok || got != want {
			t.Errorf("outputLine(%q) = %+v, %v; want %+v", line, got, ok, want)
		}
	}
	for _, line := range []string{"volume 0.850", "the output is headphones, active", "Headset (Hands-Free) now mixes at 16000 Hz", "process 4242 has no audio session yet"} {
		if o, ok := outputLine(line); ok {
			t.Errorf("outputLine(%q) = %+v, want no output said", line, o)
		}
	}
}

// The macOS helper says Core Audio's transport type, its four-character
// code without trailing spaces: Bluetooth (classic or LE), USB, HDMI,
// DisplayPort, AirPlay, built-in, virtual, aggregate (made by hand or by
// macOS) and Thunderbolt are each a bus, HDMI and DisplayPort a display
// too. Any other type, such as PCI, FireWire or AVB, says no bus.
func TestTheMacHelpersTransportTypes(t *testing.T) {
	for code, want := range map[string][2]string{
		"blue": {"", "bluetooth"}, "blea": {"", "bluetooth"}, "usb": {"", "usb"}, "hdmi": {"display", "hdmi"},
		"dprt": {"display", "displayport"}, "airp": {"", "airplay"}, "bltn": {"", "builtin"}, "virt": {"", "virtual"},
		"grup": {"", "aggregate"}, "fgrp": {"", "aggregate"}, "thun": {"", "thunderbolt"},
		"pci": {}, "1394": {}, "eavb": {}, "ccwd": {}, "USB": {}, "Blue": {},
	} {
		o, ok := outputLine("tapping player[1] on Device at 48000 Hz (tap reports 48000 Hz), transport " + code)
		if !ok || o.Name != "Device" || o.Kind != want[0] || o.Bus != want[1] {
			t.Errorf("transport %q: %+v, %v; want kind %q, bus %q", code, o, ok, want[0], want[1])
		}
	}
}

// The Windows helper says the output's kind and bus on the line after its
// mix rate line: Bluetooth and USB by name, another bus by Windows' name
// for it, none when Windows gives none. The line that says the output's
// state changed says neither.
func TestTheHelpersOutputKindLine(t *testing.T) {
	for line, want := range map[string][2]string{
		"the output is a headset, active, over USB":                           {"headset", "usb"},
		"the output is headphones, active, over Bluetooth":                    {"headphones", "bluetooth"},
		"the output is a display (HDMI or DisplayPort), active, on HDAUDIO":   {"display", "hdaudio"},
		"the output is speakers, active, on ROOT":                             {"speakers", "root"},
		"the output is an S/PDIF output, unplugged, on SWD":                   {"spdif", "swd"},
		"the output is a line output, disabled":                               {"line", ""},
		"the output is a device of unknown kind, in no known state, over USB": {"unknown", "usb"},
		"the output is a network device, not present":                         {"network", ""},
	} {
		if kind, bus, ok := outputKind(line); !ok || kind != want[0] || bus != want[1] {
			t.Errorf("outputKind(%q) = %q, %q, %v; want %q, %q", line, kind, bus, ok, want[0], want[1])
		}
	}
	for _, line := range []string{"the output is unplugged now", "the output is disabled now", "the output device of process 4242 changed",
		"recording 4242 at 48000 Hz, the mix rate of My Speakers", "the output is headphones, active, over FireWire"} {
		if kind, bus, ok := outputKind(line); ok {
			t.Errorf("outputKind(%q) = %q, %q; want neither said", line, kind, bus)
		}
	}
}

// The output a running helper says comes with its kind and bus once it
// says them, on the line after: a recording that starts again says a new
// output, with none until its own line. A kind said of no known output, as
// with --rate, says nothing.
func TestTheHelpersOutputGainsItsKindAndBus(t *testing.T) {
	var r outputReader
	type step struct {
		line string
		want Output
		ok   bool
	}
	headset := Output{Name: "Headset (Arctis)", Rate: 48000}
	usb := headset
	usb.Kind, usb.Bus = "headset", "usb"
	speakers := Output{Name: "Desk Speakers", Rate: 44100, Default: true}
	hdaudio := speakers
	hdaudio.Kind, hdaudio.Bus = "speakers", "hdaudio"
	for i, s := range []step{
		{"the output is a headset, active, over USB", Output{}, false},
		{"recording 1 at 32000 Hz, as --rate asks", Output{}, true},
		{"the output is a headset, active, over USB", Output{}, false},
		{"recording 1 at 48000 Hz, the mix rate of Headset (Arctis)", headset, true},
		{"the output is a headset, active, over USB", usb, true},
		{"volume 0.850", Output{}, false},
		{"the output is unplugged now", Output{}, false},
		{"recording 1 at 44100 Hz, the mix rate of Desk Speakers, the default output", speakers, true},
		{"the output is speakers, active, on HDAUDIO", hdaudio, true},
		{"recording 1 at 48000 Hz, the mix rate of Headset (Arctis)", headset, true},
		{"the output is a headset, active", Output{Name: "Headset (Arctis)", Rate: 48000, Kind: "headset"}, true},
	} {
		if got, ok := r.line(s.line); got != s.want || ok != s.ok {
			t.Errorf("line %d, %q: %+v, %v; want %+v, %v", i, s.line, got, ok, s.want, s.ok)
		}
	}
}

// The Windows helper says, after its kind, how many channels the output
// mixes, and whether it records them in mono, from an output of one, or in
// stereo (#1082): the output has them until a recording that starts again
// says another. Channels said of no known output, as with --rate, say
// nothing, nor does the line that starts the recording again.
func TestTheHelpersOutputSaysTheChannelsItMixes(t *testing.T) {
	var r outputReader
	type step struct {
		line string
		want Output
		ok   bool
	}
	chat := Output{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 48000, Kind: "headset", Bus: "usb"}
	mono := chat
	mono.Channels = 1
	game := Output{Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000, Kind: "headphones", Bus: "usb"}
	stereo := game
	stereo.Channels = 2
	for i, s := range []step{
		{"the output mixes 1 channel: recording in mono", Output{}, false},
		{"recording 1 at 32000 Hz, as --rate asks", Output{}, true},
		{"the output mixes 1 channel: recording in mono", Output{}, false},
		{"recording 1 at 48000 Hz, the mix rate of Headset Earphone (Arctis Pro Wireless Chat)", Output{Name: chat.Name, Rate: 48000}, true},
		{"the output is a headset, active, over USB", chat, true},
		{"the output mixes 1 channel: recording in mono", mono, true},
		{"volume 0.850", Output{}, false},
		{"the output now mixes 2 channels", Output{}, false},
		{"recording 1 at 48000 Hz, the mix rate of Headphones (Arctis Pro Wireless Game)", Output{Name: game.Name, Rate: 48000}, true},
		{"the output is headphones, active, over USB", game, true},
		{"the output mixes 2 channels: recording in stereo", stereo, true},
		{"the output mixes one channel", Output{}, false},
	} {
		if got, ok := r.line(s.line); got != s.want || ok != s.ok {
			t.Errorf("line %d, %q: %+v, %v; want %+v, %v", i, s.line, got, ok, s.want, s.ok)
		}
	}
}

// The Windows helper says the output's endpoint id last, with which the
// window opens the output's page in Sound settings: the output has it
// until a recording that starts again says another. An id said of no known
// output, as with --rate, says nothing, nor does one of another shape.
func TestTheHelpersOutputSaysItsEndpoint(t *testing.T) {
	var r outputReader
	type step struct {
		line string
		want Output
		ok   bool
	}
	const chatID, gameID = "{0.0.0.00000000}.{aaaaaaaa-0000-1111-2222-bbbbbbbbbbbb}", "{0.0.0.00000000}.{CCCCCCCC-3333-4444-5555-DDDDDDDDDDDD}"
	chat := Output{Name: "Headset Earphone (Arctis Pro Wireless Chat)", Rate: 48000, Kind: "headset", Bus: "usb", Channels: 1}
	withID := chat
	withID.Endpoint = chatID
	game := Output{Name: "Headphones (Arctis Pro Wireless Game)", Rate: 48000}
	for i, s := range []step{
		{"the output's endpoint is " + chatID, Output{}, false},
		{"recording 1 at 32000 Hz, as --rate asks", Output{}, true},
		{"the output's endpoint is " + chatID, Output{}, false},
		{"recording 1 at 48000 Hz, the mix rate of " + chat.Name, Output{Name: chat.Name, Rate: 48000}, true},
		{"the output is a headset, active, over USB", Output{Name: chat.Name, Rate: 48000, Kind: "headset", Bus: "usb"}, true},
		{"the output mixes 1 channel: recording in mono", chat, true},
		{"the output's endpoint is " + chatID, withID, true},
		{"volume 0.850", Output{}, false},
		{"recording 1 at 48000 Hz, the mix rate of " + game.Name, game, true},
		{"the output's endpoint is {headphones}", Output{}, false},
		{"the output's endpoint is " + gameID + " & calc", Output{}, false},
		{"the output's endpoint is " + gameID, Output{Name: game.Name, Rate: 48000, Endpoint: gameID}, true},
	} {
		if got, ok := r.line(s.line); got != s.want || ok != s.ok {
			t.Errorf("line %d, %q: %+v, %v; want %+v, %v", i, s.line, got, ok, s.want, s.ok)
		}
	}
}

// The Windows helper says the player's Volume Mixer slider as "volume
// 0.850"; another line, or a value out of 0..1, is not one.
func TestTheHelpersVolumeLine(t *testing.T) {
	for line, want := range map[string]float64{"volume 0.850": 0.85, "volume 0.000": 0, "volume 1.000": 1} {
		if got, ok := volumeLine(line); !ok || got != want {
			t.Errorf("volumeLine(%q) = %v, %v; want %v", line, got, ok, want)
		}
	}
	for _, line := range []string{"volume", "volume loud", "volume 1.500", "volume -0.100", "process 4242 plays to its output"} {
		if v, ok := volumeLine(line); ok {
			t.Errorf("volumeLine(%q) = %v, want no volume", line, v)
		}
	}
}

// Why the helper could not start keeps the system's error and drops the
// helper's path, which names the user's folders.
func TestTheHelpersStartErrorLosesItsPath(t *testing.T) {
	const helper = `C:\Users\Jo\AppData\Local\Spytify\spytify-tap.exe`
	for _, c := range []struct {
		err  error
		want string
	}{
		{&fs.PathError{Op: "fork/exec", Path: helper, Err: errors.New("Access is denied.")}, "fork/exec: Access is denied."},
		{&exec.Error{Name: helper, Err: &fs.PathError{Op: "stat", Path: helper, Err: fs.ErrNotExist}}, "stat: file does not exist"},
		// Its text is the system's: "%PATH%" on Windows, "$PATH" elsewhere.
		{&exec.Error{Name: helper, Err: exec.ErrNotFound}, exec.ErrNotFound.Error()},
		{errors.New("could not run " + helper + ": blocked"), "could not run <helper>: blocked"},
	} {
		if got := startError(c.err, helper); got != c.want {
			t.Errorf("startError(%v) = %q, want %q", c.err, got, c.want)
		}
	}
	if got := startError(errors.New(strings.Repeat("x", 2*stderrBytes)), helper); len(got) != stderrBytes {
		t.Errorf("a long start error kept %d bytes, want %d", len(got), stderrBytes)
	}
}

// spytify-tap neither next to the running binary nor on PATH is told apart
// from other failures, so the window can word it for the user (#934); a
// path given that does not exist is not that case.
func TestATapHelperNowhereIsNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	if _, err := FindTapHelper(""); !errors.Is(err, ErrTapHelperNotFound) {
		t.Errorf("FindTapHelper with no helper anywhere: %v, want ErrTapHelperNotFound", err)
	}
	if _, err := FindTapHelper(filepath.Join(t.TempDir(), "no-such-helper")); err == nil || errors.Is(err, ErrTapHelperNotFound) {
		t.Errorf("FindTapHelper with a missing path given: %v, want another error", err)
	}
}
