package meta

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/target"
)

const (
	mprisPath      = dbus.ObjectPath("/org/mpris/MediaPlayer2")
	mprisPlayer    = "org.mpris.MediaPlayer2.Player"
	propsInterface = "org.freedesktop.DBus.Properties"
)

// MPRIS reads the player's org.mpris.MediaPlayer2 interface on the D-Bus
// session bus. It is an OS-level interface: no keys, no account, no network.
type MPRIS struct {
	mu    sync.Mutex
	conn  *dbus.Conn
	t     target.Target
	name  string
	owner string
	last  TrackInfo
	// clock tells a Seeked signal that restates the position from a jump.
	clock posClock
	ask   restartAsk
}

// NewMPRIS returns a backend; nothing connects until Watch or Control.
func NewMPRIS() *MPRIS { return &MPRIS{} }

func (m *MPRIS) connect() (*dbus.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.conn != nil {
		return m.conn, nil
	}
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("D-Bus session bus: %w", err)
	}
	m.conn = conn
	return conn, nil
}

// resolve finds the bus name of the target, allowing ".instanceN" suffixes.
func (m *MPRIS) resolve(conn *dbus.Conn) (name, owner string, err error) {
	var names []string
	if err := conn.BusObject().Call("org.freedesktop.DBus.ListNames", 0).Store(&names); err != nil {
		return "", "", err
	}
	for _, want := range m.t.MPRISNames() {
		for _, n := range names {
			if n == want || strings.HasPrefix(n, want+".") {
				var o string
				if err := conn.BusObject().Call("org.freedesktop.DBus.GetNameOwner", 0, n).Store(&o); err == nil {
					return n, o, nil
				}
			}
		}
	}
	return "", "", ErrNoPlayer
}

func (m *MPRIS) matches(name string) bool {
	for _, want := range m.t.MPRISNames() {
		if name == want || strings.HasPrefix(name, want+".") {
			return true
		}
	}
	return false
}

// Watch subscribes to the player's property changes and to its name
// appearing and disappearing on the bus.
func (m *MPRIS) Watch(ctx context.Context, t target.Target) (<-chan Event, error) {
	m.mu.Lock()
	m.t = t
	m.mu.Unlock()
	conn, err := m.connect()
	if err != nil {
		return nil, err
	}
	rules := [][]dbus.MatchOption{
		{dbus.WithMatchObjectPath(mprisPath), dbus.WithMatchInterface(propsInterface), dbus.WithMatchMember("PropertiesChanged")},
		{dbus.WithMatchObjectPath(mprisPath), dbus.WithMatchInterface(mprisPlayer), dbus.WithMatchMember("Seeked")},
		{dbus.WithMatchSender("org.freedesktop.DBus"), dbus.WithMatchInterface("org.freedesktop.DBus"), dbus.WithMatchMember("NameOwnerChanged")},
	}
	for _, r := range rules {
		if err := conn.AddMatchSignal(r...); err != nil {
			return nil, err
		}
	}
	signals := make(chan *dbus.Signal, 64)
	conn.Signal(signals)
	out := make(chan Event, 64)

	go func() {
		defer conn.RemoveSignal(signals)
		send := func(e Event) bool {
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}
		if name, owner, err := m.resolve(conn); err == nil {
			m.setOwner(name, owner)
			for _, e := range m.snapshot(conn, time.Now()) {
				if !send(e) {
					return
				}
			}
		} else {
			send(Event{Kind: TrackChanged, PositionMs: -1})
			send(Event{Kind: StatusChanged, Status: Stopped, PositionMs: -1})
		}
		for {
			select {
			case <-ctx.Done():
				return
			case sig, ok := <-signals:
				if !ok {
					return
				}
				for _, e := range m.handle(conn, sig, time.Now()) {
					if !send(e) {
						return
					}
				}
			}
		}
	}()
	return out, nil
}

func (m *MPRIS) setOwner(name, owner string) {
	m.mu.Lock()
	m.name, m.owner = name, owner
	m.mu.Unlock()
}

func (m *MPRIS) current() (name, owner string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.name, m.owner
}

// snapshot reads the current item, status and position.
func (m *MPRIS) snapshot(conn *dbus.Conn, at time.Time) []Event {
	name, _ := m.current()
	obj := conn.Object(name, mprisPath)
	var props map[string]dbus.Variant
	if err := obj.Call(propsInterface+".GetAll", 0, mprisPlayer).Store(&props); err != nil {
		// Nothing read: no item, as reported, so the item the player says
		// next is a new one, even the one it had before (#1107).
		m.mu.Lock()
		m.last = TrackInfo{}
		m.mu.Unlock()
		return []Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}
	}
	info := ParseMetadata(props["Metadata"])
	pos := int64(-1)
	if v, ok := props["Position"]; ok {
		if us, ok := toInt64(v.Value()); ok {
			pos = us / 1000
		}
	}
	status := parseStatus(props["PlaybackStatus"])
	m.mu.Lock()
	m.last = info
	m.clock = posClock{ms: pos, at: at, playing: status == Playing}
	m.mu.Unlock()
	out := []Event{
		{Kind: TrackChanged, Track: info, PositionMs: pos},
		{Kind: StatusChanged, Status: status, PositionMs: pos},
	}
	if v, ok := props["Volume"]; ok && !info.Empty() {
		out = append(out, volumeEvent(v)...)
	}
	return out
}
