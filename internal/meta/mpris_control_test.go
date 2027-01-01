package meta

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// controlledMPRIS is the backend with the player found on bus.
func controlledMPRIS(t *testing.T, bus *fakeBus) *MPRIS {
	t.Helper()
	m := NewMPRIS()
	m.conn = bus.connect(t)
	m.Target(target.Target{MPRISName: testPlayerName})
	m.setOwner(testPlayerName, testPlayerOwner)
	return m
}

// Each command is the player's method, sent unless the player says it
// cannot; a player that does not say is sent it.
func TestEachMPRISCommandIsItsMethod(t *testing.T) {
	for _, c := range []struct {
		what  string
		cmd   proto.PlayerCmd
		props map[string]dbus.Variant
		fail  map[string]string
		calls []string
		err   string
	}{
		{"play", proto.CmdPlay, map[string]dbus.Variant{"CanPlay": dbus.MakeVariant(true)}, nil, []string{"Play"}, ""},
		{"pause", proto.CmdPause, map[string]dbus.Variant{"CanPause": dbus.MakeVariant(true)}, nil, []string{"Pause"}, ""},
		{"next", proto.CmdNext, map[string]dbus.Variant{"CanGoNext": dbus.MakeVariant(true)}, nil, []string{"Next"}, ""},
		{"previous", proto.CmdPrevious, map[string]dbus.Variant{"CanGoPrevious": dbus.MakeVariant(true)}, nil, []string{"Previous"}, ""},
		{"play, the player cannot", proto.CmdPlay, map[string]dbus.Variant{"CanPlay": dbus.MakeVariant(false)}, nil, nil, ErrUnsupported.Error()},
		{"next, cannot as a number", proto.CmdNext, map[string]dbus.Variant{"CanGoNext": dbus.MakeVariant(int32(1))}, nil, nil, ErrUnsupported.Error()},
		{"pause, the player does not say", proto.CmdPause, map[string]dbus.Variant{}, nil, []string{"Pause"}, ""},
		{"previous, refused", proto.CmdPrevious, map[string]dbus.Variant{"CanGoPrevious": dbus.MakeVariant(true)}, map[string]string{"Previous": "org.mpris.MediaPlayer2.Error.Refused"}, []string{"Previous"}, "the fake bus fails Previous"},
		{"rewind", "rewind", map[string]dbus.Variant{}, nil, nil, ErrUnsupported.Error()},
	} {
		bus := newFakeBus()
		bus.props = c.props
		for k, v := range c.fail {
			bus.fail[k] = v
		}
		m := controlledMPRIS(t, bus)
		err := m.Control(c.cmd)
		if got := errText(err); got != c.err {
			t.Errorf("%s: %q, want %q", c.what, got, c.err)
		}
		if got := bus.called(); !reflect.DeepEqual(got, c.calls) {
			t.Errorf("%s: called %q, want %q", c.what, got, c.calls)
		}
	}
	// No player found: the command fails with the search.
	bus := newFakeBus()
	m := NewMPRIS()
	m.conn = bus.connect(t)
	m.Target(target.Target{MPRISName: testPlayerName})
	if err := m.Control(proto.CmdPlay); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("no player: %v", err)
	}
}

func errText(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

// A restart sets the item's position to 0 by its id, or seeks back past
// its start when its id is no object path; it is awaited from before it is
// sent, until it fails.
func TestAnMPRISRestart(t *testing.T) {
	for _, c := range []struct {
		what   string
		id     string
		props  map[string]dbus.Variant
		fail   map[string]string
		calls  []string
		err    string
		waited bool
	}{
		{"by its id", "/track/1", map[string]dbus.Variant{"CanSeek": dbus.MakeVariant(true)}, nil, []string{"SetPosition /track/1 0"}, "", true},
		{"no id", "", map[string]dbus.Variant{}, nil, []string{"Seek -1099511627776"}, "", true},
		{"an id that is no path", "vendor:track:1", map[string]dbus.Variant{}, nil, []string{"Seek -1099511627776"}, "", true},
		{"the player cannot seek", "/track/1", map[string]dbus.Variant{"CanSeek": dbus.MakeVariant(false)}, nil, nil, ErrUnsupported.Error(), false},
		{"refused", "/track/1", map[string]dbus.Variant{}, map[string]string{"SetPosition": "org.mpris.MediaPlayer2.Error.Refused"}, []string{"SetPosition /track/1 0"}, "the fake bus fails SetPosition", false},
	} {
		bus := newFakeBus()
		bus.props = c.props
		for k, v := range c.fail {
			bus.fail[k] = v
		}
		m := controlledMPRIS(t, bus)
		m.mu.Lock()
		m.last = TrackInfo{ID: c.id, Title: "Song"}
		m.mu.Unlock()
		err := m.Control(proto.CmdRestart)
		if got := errText(err); got != c.err {
			t.Errorf("%s: %q, want %q", c.what, got, c.err)
		}
		if got := bus.called(); !reflect.DeepEqual(got, c.calls) {
			t.Errorf("%s: called %q, want %q", c.what, got, c.calls)
		}
		if waited := m.ask.by.Load() != 0; waited != c.waited {
			t.Errorf("%s: restart awaited %v, want %v", c.what, waited, c.waited)
		}
	}
	m := NewMPRIS()
	m.conn = newFakeBus().connect(t)
	m.Target(target.Target{MPRISName: testPlayerName})
	if err := m.Control(proto.CmdRestart); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("no player: %v", err)
	}
}

// The player's own volume, read and set through its Volume property.
func TestTheMPRISVolume(t *testing.T) {
	for _, c := range []struct {
		what  string
		props map[string]dbus.Variant
		want  float64
		err   error
	}{
		{"a volume", map[string]dbus.Variant{"Volume": dbus.MakeVariant(0.75)}, 0.75, nil},
		{"none", map[string]dbus.Variant{}, 0, ErrUnsupported},
		{"no number", map[string]dbus.Variant{"Volume": dbus.MakeVariant("loud")}, 0, ErrUnsupported},
	} {
		m := controlledMPRIS(t, &fakeBus{names: map[string]string{}, fail: map[string]string{}, props: c.props})
		if v, err := m.Volume(); v != c.want || !errors.Is(err, c.err) {
			t.Errorf("%s: %v, %v; want %v, %v", c.what, v, err, c.want, c.err)
		}
	}

	bus := newFakeBus()
	m := controlledMPRIS(t, bus)
	if err := m.SetVolume(0.5); err != nil || !reflect.DeepEqual(bus.called(), []string{"Set Volume 0.5"}) {
		t.Errorf("set: %v, called %q", err, bus.called())
	}
	bus = newFakeBus()
	bus.fail["Set Volume"] = "org.freedesktop.DBus.Error.PropertyReadOnly"
	m = controlledMPRIS(t, bus)
	if err := m.SetVolume(0.5); !errors.Is(err, ErrUnsupported) || !strings.HasSuffix(err.Error(), ": org.freedesktop.DBus.Error.PropertyReadOnly") {
		t.Errorf("read only: %v", err)
	}
	// The bus gone, the error is the bus's.
	m.conn.Close()
	if err := m.SetVolume(0.5); err == nil || errors.Is(err, ErrUnsupported) {
		t.Errorf("no bus: %v", err)
	}

	none := NewMPRIS()
	none.conn = newFakeBus().connect(t)
	none.Target(target.Target{MPRISName: testPlayerName})
	if _, err := none.Volume(); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("volume, no player: %v", err)
	}
	if err := none.SetVolume(0.5); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("set volume, no player: %v", err)
	}
}

// With no session bus, every command, the volume and a restart say so;
// a restart asked is not awaited.
func TestTheMPRISControlWithNoBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "spytify-test:")
	m := NewMPRIS()
	m.Target(target.Target{MPRISName: testPlayerName})
	noBus := func(what string, err error) {
		t.Helper()
		if err == nil || !strings.HasPrefix(err.Error(), "D-Bus session bus: ") {
			t.Errorf("%s: %v", what, err)
		}
	}
	noBus("play", m.Control(proto.CmdPlay))
	noBus("restart", m.Control(proto.CmdRestart))
	if m.ask.by.Load() != 0 {
		t.Error("a restart that could not be sent is awaited")
	}
	_, err := m.Volume()
	noBus("volume", err)
	noBus("set volume", m.SetVolume(0.5))
}
