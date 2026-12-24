//go:build linux

package platform

import (
	"os/exec"
	"regexp"
	"strings"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// New returns PipeWire (or PulseAudio) capture and MPRIS metadata.
func (b Backends) New(t target.Target) (capture.Capture, meta.NowPlaying, error) {
	c, err := capture.NewLinux(b.logf)
	if err != nil {
		return nil, nil, err
	}
	c.MuteOutput = b.mute()
	c.ProtectOutput = b.ProtectOutput != nil && b.ProtectOutput()
	m := meta.NewMPRIS()
	m.Target(t)
	return c, m, nil
}

// Probe checks what the Linux backends need.
func (b Backends) Probe(target.Target) []proto.Check {
	var checks []proto.Check
	tools := func(names ...string) bool {
		for _, n := range names {
			if _, err := exec.LookPath(n); err != nil {
				return false
			}
		}
		return true
	}
	switch {
	case tools("pw-record", "pw-dump"):
		checks = append(checks, proto.Check{ID: proto.CheckCapture, Name: "capture", OK: true, Detail: "PipeWire (pw-record)", Args: []string{"pipewire"}})
		if tools("pw-metadata") {
			checks = append(checks, rateCheck())
		}
	case tools("parec", "pactl"):
		checks = append(checks, proto.Check{ID: proto.CheckCapture, Name: "capture", OK: true, Detail: "PulseAudio (parec)", Args: []string{"pulseaudio"}})
	default:
		checks = append(checks, proto.Check{ID: proto.CheckCapture, Name: "capture", OK: false, Detail: "install pipewire-bin (pw-record, pw-dump) or pulseaudio-utils"})
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		checks = append(checks, proto.Check{ID: proto.CheckSessionBus, Name: "D-Bus session bus", OK: false, Detail: err.Error()})
	} else {
		conn.Close()
		checks = append(checks, proto.Check{ID: proto.CheckSessionBus, Name: "D-Bus session bus", OK: true})
	}
	return checks
}

var allowedRates = regexp.MustCompile(`key:'clock\.allowed-rates' value:'\[([^\]]*)\]'`)

// rateCheck advises when PipeWire can only run at 48 kHz: 44.1 kHz players
// are then resampled once before they are recorded, and recording still
// works.
func rateCheck() proto.Check {
	out, err := proc.Command("pw-metadata", "-n", "settings", "0").Output()
	if err != nil {
		out = nil
	}
	return ratesCheck(out)
}

// ratesCheck reads the allowed rates in pw-metadata's settings.
func ratesCheck(settings []byte) proto.Check {
	m := allowedRates.FindSubmatch(settings)
	if m == nil {
		return proto.Check{ID: proto.CheckSampleRates, Name: "PipeWire sample rates", OK: true, Advice: true, Detail: "allowed rates unknown"}
	}
	rates := strings.Fields(strings.ReplaceAll(string(m[1]), ",", " "))
	for _, r := range rates {
		if r == "44100" {
			return proto.Check{ID: proto.CheckSampleRates, Name: "PipeWire sample rates", OK: true, Advice: true, Detail: strings.Join(rates, ", ") + " Hz", Args: rates}
		}
	}
	return proto.Check{ID: proto.CheckSampleRates, Name: "PipeWire sample rates", OK: false, Advice: true, Args: rates, Detail: "only " + strings.Join(rates, ", ") +
		" Hz: 44.1 kHz tracks are resampled once. To record them unchanged, put context.properties = { default.clock.allowed-rates = [ 44100 48000 ] }" +
		" in a .conf file under ~/.config/pipewire/pipewire.conf.d/, then log out and back in"}
}
