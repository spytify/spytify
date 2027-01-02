package model

import (
	"cmp"
	"fmt"
	"math"
	"regexp"
	"strconv"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/pkg/proto"
)

// LosslessRate is a CD's rate: an output device that mixes below it lowers
// the quality of what is recorded from it.
const LosslessRate = 44100

// KHz is rate, in Hz, in kHz with one decimal where it needs one: 16 kHz,
// 44.1 kHz.
func KHz(rate int) string {
	return fmt.Sprintf(lang.DeviceRate, math.Round(float64(rate)/100)/10)
}

// OutputText is the output device the player plays to, as the app bar says
// it: its name and rate, and that it is the default output while the
// player had no audio session yet.
func OutputText(o proto.PlayerOutput) string {
	f := lang.PlayerOutput
	if o.Default {
		f = lang.PlayerOutputDefault
	}
	return fmt.Sprintf(f, o.Name, KHz(o.Rate))
}

// LowRate says whether the player's output device, nil when not known,
// mixes below LosslessRate on goos, which the Record tab's banner then says.
// Never on Linux: PipeWire already has a virtual output for the player, the
// muted sink player.mute_output plays it into, so a virtual device to
// install has nothing to add there.
func LowRate(o *proto.PlayerOutput, goos string) bool {
	return goos != "linux" && o != nil && o.Rate > 0 && o.Rate < LosslessRate
}

// LowRateText is the Record tab's banner for an output device that mixes
// below LosslessRate: what it found, which where to set the device back
// (SoundSettings), the advice to use a virtual device, lang.VirtualDevice,
// and a link to one follow.
func LowRateText(o proto.PlayerOutput, player string) string {
	return fmt.Sprintf(lang.LowRateOutput, player, o.Name, KHz(o.Rate))
}

// Mono says whether the player's output device, nil when not known, mixes
// one channel on goos, which the Record tab's banner then says: the
// recorder records it in mono, and a sound on one side of the stereo can be
// lost, as from a USB headset's chat output, which gives the recording its
// left channel alone (#1081, #1082). Windows alone says it; never on Linux, as
// LowRate.
func Mono(o *proto.PlayerOutput, goos string) bool {
	return goos != "linux" && o != nil && o.Channels == 1
}

// MonoText is the Record tab's banner for an output device that mixes one
// channel: what it found, which where to set the device back
// (SoundSettings), the advice to play to another output or, for lossless
// sound, to a virtual device, lang.AnotherOutput, and a link to one follow.
func MonoText(o proto.PlayerOutput, player string) string {
	return fmt.Sprintf(lang.MonoOutput, player, o.Name)
}

// Where an output's format is set: on Windows, one output's page in Sound
// settings, by its endpoint id, or the Sound page, which lists them; on
// macOS, Audio MIDI Setup, the only place that sets an output's rate and
// channels.
const (
	soundSettings       = "ms-settings:sound"
	soundDeviceSettings = "ms-settings:sound-properties?endpointId="
	audioMIDISetup      = "/System/Applications/Utilities/Audio MIDI Setup.app"
)

// endpointID is a Windows output's endpoint id, as Core Audio gives it.
// Any other text, which a recorder could say, never reaches the link.
var endpointID = regexp.MustCompile(`^\{[0-9.]+\}\.\{[0-9A-Fa-f-]{36}\}$`)

// SoundSettings is where the user sets output o back to the player's
// quality, stereo at 48 kHz, for alert on goos: link is what the alert's
// link to it says, and target what the shell opens, never a program. On
// Windows, the output's page in Sound settings, or the Sound page while its
// endpoint id is not known; on macOS, Audio MIDI Setup. None, "", for an
// alert that is not of quality, nor on Linux, where LowRate and Mono never
// are.
func SoundSettings(alert OutputAlert, o proto.PlayerOutput, goos string) (link, target string) {
	if alert != OutputLowRate && alert != OutputMono {
		return "", ""
	}
	switch goos {
	case "windows":
		if endpointID.MatchString(o.Endpoint) {
			return lang.SoundSettings, soundDeviceSettings + o.Endpoint
		}
		return lang.SoundSettings, soundSettings
	case "darwin":
		return lang.AudioMIDISetup, audioMIDISetup
	}
	return "", ""
}

// NoOutput says whether, on goos, the player plays to no output while only
// silence is heard: the recorder records from the default output when the
// player has no audio session on any output that is on, as when the one it
// played to went to sleep or was unplugged. Windows alone says so.
func NoOutput(o *proto.PlayerOutput, silent bool, goos string) bool {
	return goos == "windows" && silent && o != nil && o.Default
}

// OutputAlert is what the Record tab and Diagnostics say of the player's
// output device.
type OutputAlert int

const (
	// OutputFine is an output fit for recording, or none known.
	OutputFine OutputAlert = iota
	// OutputLowRate is an output under LosslessRate (LowRate).
	OutputLowRate
	// OutputNone is no output while only silence is heard (NoOutput).
	OutputNone
	// OutputCanVanish is an output that can disappear (CanVanish), which
	// Diagnostics alone says: OutputAlertOf, the Record tab's, never is.
	OutputCanVanish
	// OutputMono is an output that mixes one channel (Mono).
	OutputMono
)

// CanVanish says whether the player's output device, nil when not known,
// can disappear while it plays, on goos: a Bluetooth or USB device, which
// goes when it is turned off, out of range or unplugged, or a screen's HDMI
// or DisplayPort output, which goes when the screen sleeps, and on macOS an
// AirPlay receiver, which goes when it sleeps or leaves the network. Never
// a virtual device, on Windows' root or software bus, such as VB-Cable, nor
// a sound card's speakers, line out or headphone jack. On macOS, never a
// virtual, built-in or aggregate device either, nor a Thunderbolt one: an
// audio interface or a dock, which stays on the desk. Windows and macOS
// alone say an output's bus.
func CanVanish(o *proto.PlayerOutput, goos string) bool {
	switch {
	case o == nil:
		return false
	case goos == "darwin":
		switch o.Bus {
		case proto.OutputBusBluetooth, proto.OutputBusUSB, proto.OutputBusHDMI, proto.OutputBusDisplayPort, proto.OutputBusAirPlay:
			return true
		}
		return false
	case goos != "windows":
		return false
	}
	switch o.Bus {
	case proto.OutputBusBluetooth, proto.OutputBusUSB:
		return true
	case proto.OutputBusRoot, proto.OutputBusSoftware:
		return false
	}
	return o.Kind == proto.OutputKindDisplay
}

// VanishText is what Diagnostics says of an output that can disappear
// (CanVanish): what it is and when it goes, which the advice to use a
// virtual device, lang.KeepRecordingAlways, and a link to one follow.
func VanishText(o proto.PlayerOutput, player string) string {
	if o.Bus == proto.OutputBusAirPlay {
		return fmt.Sprintf(lang.CanVanishAirPlay, player, o.Name)
	}
	if o.Bus != proto.OutputBusBluetooth && o.Bus != proto.OutputBusUSB {
		return fmt.Sprintf(lang.CanVanishDisplay, player, o.Name)
	}
	bus, one, many := lang.BusUSB, lang.CanVanishUSB, lang.CanVanishUSBPlural
	if o.Bus == proto.OutputBusBluetooth {
		bus, one, many = lang.BusBluetooth, lang.CanVanishBluetooth, lang.CanVanishBluetoothPlural
	}
	switch o.Kind {
	case proto.OutputKindHeadset:
		return fmt.Sprintf(one, player, o.Name, fmt.Sprintf(lang.VanishingHeadset, bus))
	case proto.OutputKindHeadphones:
		return fmt.Sprintf(many, player, o.Name, fmt.Sprintf(lang.VanishingHeadphones, bus))
	case proto.OutputKindSpeakers:
		return fmt.Sprintf(many, player, o.Name, fmt.Sprintf(lang.VanishingSpeakers, bus))
	}
	return fmt.Sprintf(one, player, o.Name, fmt.Sprintf(lang.VanishingDevice, bus))
}

// OutputAlertOf is what is wrong with the player's output o, nil when not
// known, on goos, silent being whether only silence is heard. No output
// comes first: it is why nothing is heard. A low rate comes before one
// channel, as a Bluetooth headset in a call has both, and its rate says
// more.
func OutputAlertOf(o *proto.PlayerOutput, silent bool, goos string) OutputAlert {
	switch {
	case NoOutput(o, silent, goos):
		return OutputNone
	case LowRate(o, goos):
		return OutputLowRate
	case Mono(o, goos):
		return OutputMono
	}
	return OutputFine
}

// AlertText is what the Record tab and Diagnostics say of alert: what was
// found, then the advice that a link to a virtual device ends. playedTo is
// the output the player last played to, "" when none is known: the alert
// for no output names it, else the default output o. It then says to bring
// the player back to this computer, as it may play on another device of
// the account (#802): nothing read tells that from an output asleep.
func AlertText(alert OutputAlert, o proto.PlayerOutput, playedTo, player string) (found, advice string) {
	switch alert {
	case OutputLowRate:
		return LowRateText(o, player), lang.VirtualDevice
	case OutputMono:
		return MonoText(o, player), lang.AnotherOutput
	case OutputNone:
		found = fmt.Sprintf(lang.NoOutputDefault, player, o.Name)
		if playedTo != "" && playedTo != o.Name {
			found = fmt.Sprintf(lang.NoOutputPlayedTo, player, playedTo)
		}
		return found + " " + fmt.Sprintf(lang.OtherDevice, player), lang.KeepRecording
	case OutputCanVanish:
		return VanishText(o, player), lang.KeepRecordingAlways
	}
	return "", ""
}

// CheckPlayerOutput is the window's check of the output device the player
// plays to (OutputCheck).
const CheckPlayerOutput proto.CheckID = "player_output"

// outputAlertArg is what OutputCheck says went wrong, in its second Arg.
var outputAlertArg = map[OutputAlert]string{OutputFine: "", OutputLowRate: "low_rate", OutputNone: "no_output", OutputCanVanish: "can_vanish", OutputMono: "mono"}

// OutputCheck is the player output check, out of the output the recorder
// said last, nil for none yet, false then, and whether only silence is
// heard. It fails as advice: recording works at a lower quality or in
// mono, the player heard check fails as well, or recording works until the
// output disappears. It names no device, as a check may be sent to the
// developers: the window says the device beside it. Its Args are the
// output's rate and what went wrong (low_rate, no_output, can_vanish,
// mono), then, for an output that can disappear, its kind and bus.
func OutputCheck(o *proto.PlayerOutput, silent bool, goos string) (proto.Check, bool) {
	if o == nil {
		return proto.Check{}, false
	}
	alert := OutputAlertOf(o, silent, goos)
	if alert == OutputFine && CanVanish(o, goos) {
		alert = OutputCanVanish
	}
	c := proto.Check{ID: CheckPlayerOutput, Name: "player output", OK: alert == OutputFine, Advice: true,
		Args: []string{strconv.Itoa(o.Rate), outputAlertArg[alert]}}
	switch alert {
	case OutputLowRate:
		c.Detail = fmt.Sprintf("the player's output mixes at %d Hz, under %d Hz", o.Rate, LosslessRate)
	case OutputNone:
		c.Detail = "the player plays to no output that is on while only silence is heard"
	case OutputMono:
		c.Detail = "the player's output mixes one channel: it is recorded in mono"
	case OutputCanVanish:
		c.Detail = fmt.Sprintf("the player's output, %s on %s, can disappear", cmp.Or(o.Kind, "unknown"), cmp.Or(o.Bus, "an unknown bus"))
		c.Args = append(c.Args, o.Kind, o.Bus)
	default:
		c.Detail = fmt.Sprintf("the player's output mixes at %d Hz", o.Rate)
	}
	return c, true
}

// OutputCheckAlert is what a player output check says went wrong.
func OutputCheckAlert(c proto.Check) OutputAlert {
	for a, arg := range outputAlertArg {
		if a != OutputFine && len(c.Args) > 1 && c.Args[1] == arg {
			return a
		}
	}
	return OutputFine
}
