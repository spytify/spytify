package model

import (
	"fmt"
	"math"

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
// below LosslessRate: what it found, which the advice to use a virtual
// device, lang.VirtualDevice, and a link to one follow.
func LowRateText(o proto.PlayerOutput, player string) string {
	return fmt.Sprintf(lang.LowRateOutput, player, o.Name, KHz(o.Rate))
}
