package meta

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

func (m *MPRIS) player() (dbus.BusObject, error) {
	conn, err := m.connect()
	if err != nil {
		return nil, err
	}
	name, _ := m.current()
	if name == "" {
		m.mu.Lock()
		if len(m.t.ProcessNames) == 0 && m.t.MPRISName == "" {
			m.mu.Unlock()
			return nil, ErrNoPlayer
		}
		m.mu.Unlock()
		n, o, err := m.resolve(conn)
		if err != nil {
			return nil, err
		}
		m.setOwner(n, o)
		name = n
	}
	return conn.Object(name, mprisPath), nil
}

// Target sets the player for Control and Volume without watching it.
func (m *MPRIS) Target(t target.Target) {
	m.mu.Lock()
	m.t = t
	m.mu.Unlock()
}

// Control sends a transport command through MPRIS, never through window
// focus or synthetic keys.
func (m *MPRIS) Control(cmd proto.PlayerCmd) error {
	if cmd == proto.CmdRestart {
		return m.restart()
	}
	method := map[proto.PlayerCmd]string{proto.CmdPlay: "Play", proto.CmdPause: "Pause", proto.CmdNext: "Next", proto.CmdPrevious: "Previous"}[cmd]
	if method == "" {
		return ErrUnsupported
	}
	obj, err := m.player()
	if err != nil {
		return err
	}
	var can bool
	canProp := map[string]string{"Play": "CanPlay", "Pause": "CanPause", "Next": "CanGoNext", "Previous": "CanGoPrevious"}[method]
	if v, err := obj.GetProperty(mprisPlayer + "." + canProp); err == nil {
		can, _ = v.Value().(bool)
		if !can {
			return ErrUnsupported
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return obj.CallWithContext(ctx, mprisPlayer+"."+method, 0).Err
}

// restart seeks the current track to its start.
func (m *MPRIS) restart() error {
	obj, err := m.player()
	if err != nil {
		return err
	}
	if v, err := obj.GetProperty(mprisPlayer + ".CanSeek"); err == nil {
		if can, _ := v.Value().(bool); !can {
			return ErrUnsupported
		}
	}
	m.mu.Lock()
	id := m.last.ID
	m.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	// Armed first: the player's Seeked may come before its answer.
	m.ask.arm(time.Now())
	if id != "" && dbus.ObjectPath(id).IsValid() {
		err = obj.CallWithContext(ctx, mprisPlayer+".SetPosition", 0, dbus.ObjectPath(id), int64(0)).Err
	} else {
		// Seeking back past the start puts the position at 0.
		err = obj.CallWithContext(ctx, mprisPlayer+".Seek", 0, int64(-1<<40)).Err
	}
	if err != nil {
		m.ask.disarm()
	}
	return err
}

func (m *MPRIS) Volume() (float64, error) {
	obj, err := m.player()
	if err != nil {
		return 0, err
	}
	v, err := obj.GetProperty(mprisPlayer + ".Volume")
	if err != nil {
		return 0, ErrUnsupported
	}
	f, ok := v.Value().(float64)
	if !ok {
		return 0, ErrUnsupported
	}
	return f, nil
}

func (m *MPRIS) SetVolume(v float64) error {
	obj, err := m.player()
	if err != nil {
		return err
	}
	if err := obj.SetProperty(mprisPlayer+".Volume", dbus.MakeVariant(v)); err != nil {
		var derr dbus.Error
		if errors.As(err, &derr) {
			return fmt.Errorf("%w: %s", ErrUnsupported, derr.Name)
		}
		return err
	}
	return nil
}
