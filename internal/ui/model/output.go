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
// mixes below LosslessRate.
func LowRate(o *proto.PlayerOutput) bool {
	return o != nil && o.Rate > 0 && o.Rate < LosslessRate
}

// LowRateText is the Record tab's banner for an output device that mixes
// below LosslessRate: what it found, then, on goos but Linux, the advice
// that the link to a virtual device ends.
func LowRateText(o proto.PlayerOutput, player, goos string) (found, advice string) {
	found = fmt.Sprintf(lang.LowRateOutput, player, o.Name, KHz(o.Rate))
	if goos != "linux" {
		advice = lang.VirtualDevice
	}
	return found, advice
}
