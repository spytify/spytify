//go:build !release

package platform

import (
	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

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
