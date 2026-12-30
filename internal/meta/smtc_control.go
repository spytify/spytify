package meta

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/spytify/spytify/pkg/proto"
)

// watchMixer reports the player's Volume Mixer slider, as the media session
// API has no volume: when first read and each time it changes. The capture
// helper reads it as it records and says when it changes; a helper started
// again says it once more, which is no change.
func watchMixer(ctx context.Context, volumes <-chan float64, out chan<- Event) {
	known, last := false, 0.0
	for {
		select {
		case v := <-volumes:
			if known && v == last {
				continue
			}
			known, last = true, v
			select {
			case out <- Event{Kind: VolumeChanged, Volume: v, PositionMs: -1}:
			case <-ctx.Done():
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (m *SMTC) Control(cmd proto.PlayerCmd) error {
	switch cmd {
	case proto.CmdPlay, proto.CmdPause, proto.CmdNext, proto.CmdPrevious, proto.CmdRestart:
	default:
		return ErrUnsupported
	}
	names := m.current()
	if len(names) == 0 {
		return ErrNoPlayer
	}
	api, err := openSMTC()
	if err != nil {
		return err
	}
	if cmd == proto.CmdRestart {
		// Armed first: a poll may see the restart before the call
		// returns.
		m.ask.arm(time.Now())
	}
	err = api.control(names, cmd)
	if err != nil && cmd == proto.CmdRestart {
		m.ask.disarm()
	}
	switch {
	case errors.Is(err, ErrNoPlayer) && m.Running != nil && m.Running():
		if apps, aerr := api.apps(); aerr == nil && NoAppID(apps) {
			return ErrNoAppID
		}
		return ErrNoMediaSession
	case errors.Is(err, errRefused):
		return fmt.Errorf("the player refused %q", cmd)
	case err != nil:
		return err
	}
	return nil
}

func (m *SMTC) Volume() (float64, error) {
	if m.Mixer == nil {
		return 0, ErrUnsupported
	}
	return m.Mixer.Volume()
}

func (m *SMTC) SetVolume(v float64) error {
	if m.Mixer == nil {
		return ErrUnsupported
	}
	return m.Mixer.SetVolume(v)
}

// awaitFirst and awaitLast bound the wait between two looks at a call the
// player answers. The wait doubles from the first: most calls end within a
// few milliseconds, and looking every millisecond woke each poll a burst
// of times, four polls a second (#847).
const (
	awaitFirst = time.Millisecond
	awaitLast  = 16 * time.Millisecond
)

// nextAwait is the wait after d.
func nextAwait(d time.Duration) time.Duration { return min(d*2, awaitLast) }
