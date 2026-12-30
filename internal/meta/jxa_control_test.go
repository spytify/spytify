package meta

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// The scripting backend's player, and what it does with none: it starts
// nothing, and a restart asked of no player is no restart awaited.
func TestTheScriptingBackendWithNoPlayer(t *testing.T) {
	j := NewJXA()
	if j.Interval != 250*time.Millisecond {
		t.Errorf("interval %v", j.Interval)
	}
	j.Target(target.Target{BundleID: "com.example.player", ProcessNames: []string{"Player.app"}, DurationUnit: "s"})
	if j.specifier() != "com.example.player" || j.unit != "s" {
		t.Errorf("player %q, unit %q", j.specifier(), j.unit)
	}
	j.Target(target.Target{ProcessNames: []string{"Player.app"}})
	if j.specifier() != "Player" || j.unit != "" {
		t.Errorf("player %q, unit %q", j.specifier(), j.unit)
	}

	none := NewJXA()
	if _, err := none.Watch(context.Background(), target.Target{}); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("watch: %v", err)
	}
	for _, cmd := range []proto.PlayerCmd{proto.CmdPlay, proto.CmdPause, proto.CmdNext, proto.CmdPrevious, proto.CmdRestart} {
		if err := none.Control(cmd); !errors.Is(err, ErrNoPlayer) {
			t.Errorf("%s: %v", cmd, err)
		}
		if by := none.ask.by.Load(); by != 0 {
			t.Errorf("%s: a restart awaited until %d", cmd, by)
		}
	}
	if err := none.Control("rewind"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("rewind: %v", err)
	}
	if _, err := none.Volume(); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("volume: %v", err)
	}
	if err := none.SetVolume(0.5); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("set volume: %v", err)
	}
}
