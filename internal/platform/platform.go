// Package platform picks the capture and metadata backends of the running
// OS, or the fake player for tests and demos.
package platform

import (
	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// Backends are the OS backends; Logf receives their diagnostics.
type Backends struct {
	Logf func(format string, args ...any)
	// TapHelper is the macOS capture helper path ("" = next to spytifyd).
	TapHelper string
	// MuteOutput reads player.mute_output when a session starts.
	MuteOutput func() bool
	// KeepAwake reads recorder.keep_awake when a session starts, for the
	// macOS capture helper, which keeps the computer awake there.
	KeepAwake func() bool
	// ProtectOutput reads player.protect_output when a session starts, on
	// Windows and Linux; on Windows, StateDir keeps the player's own output
	// meanwhile.
	ProtectOutput func() bool
	StateDir      string
}

func (b Backends) mute() bool { return b.MuteOutput != nil && b.MuteOutput() }

func (b Backends) keepAwake() bool { return b.KeepAwake != nil && b.KeepAwake() }

func (b Backends) logf(format string, args ...any) {
	if b.Logf != nil {
		b.Logf(format, args...)
	}
}

// Fake drives a session from a timeline file instead of a real player.
type Fake struct {
	Timeline *fake.Timeline
	Realtime bool
	// Control sends the timeline's actions, each when the stream reaches
	// its moment, as a client sends player.control: the recorder's own
	// Control, as the scenario tests send them. Nil sends them to the
	// player alone.
	Control func(proto.PlayerCmd) error
	// Logf receives a line for each action sent.
	Logf func(format string, args ...any)
}

func (f Fake) New(target.Target) (capture.Capture, meta.NowPlaying, error) {
	p, err := fake.NewPlayer(f.Timeline, f.Realtime)
	if err != nil {
		return nil, nil, err
	}
	b := fake.NewBackend(p)
	send := f.Control
	if send == nil {
		send = b.Control
	}
	for _, a := range f.Timeline.Actions {
		at, cmd := a.AtMs, proto.PlayerCmd(a.Cmd)
		p.At(at, func() {
			err := send(cmd)
			if f.Logf == nil {
				return
			}
			if err != nil {
				f.Logf("timeline: player.control %s at %d ms: %v", cmd, at, err)
				return
			}
			f.Logf("timeline: player.control %s at %d ms", cmd, at)
		})
	}
	return b, b, nil
}

func (f Fake) Probe(target.Target) []proto.Check {
	return []proto.Check{{ID: proto.CheckFakePlayer, Name: "fake player", OK: true, Detail: f.Timeline.Name}}
}
