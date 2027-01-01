package meta

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/target"
)

// nextEvents reads n events, or fails after 10 s.
func nextEvents(t *testing.T, events <-chan Event, n int) []Event {
	t.Helper()
	var got []Event
	timeout := time.After(10 * time.Second)
	for len(got) < n {
		select {
		case e := <-events:
			got = append(got, e)
		case <-timeout:
			t.Fatalf("events so far %+v, want %d", got, n)
		}
	}
	return got
}

// The watch reads the player once it found it on the bus, then follows
// its signals: the item, the status and the volume, the player gone and
// back. It ends with its context, or with the bus.
func TestTheMPRISWatchFollowsThePlayer(t *testing.T) {
	bus := newFakeBus()
	bus.names[testPlayerName+".instance3"] = testPlayerOwner
	bus.props = map[string]dbus.Variant{
		"Metadata":       testSong("Song"),
		"PlaybackStatus": dbus.MakeVariant("Playing"),
		"Position":       dbus.MakeVariant(int64(5_000_000)),
		"Volume":         dbus.MakeVariant(0.5),
	}
	m := NewMPRIS()
	m.conn = bus.connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{MPRISName: testPlayerName})
	if err != nil {
		t.Fatal(err)
	}
	song := ParseMetadata(testSong("Song"))
	want := []Event{
		{Kind: TrackChanged, Track: song, PositionMs: 5000},
		{Kind: StatusChanged, Status: Playing, PositionMs: 5000},
		{Kind: VolumeChanged, Volume: 0.5, PositionMs: -1},
	}
	if got := nextEvents(t, events, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("first events %+v, want %+v", got, want)
	}
	if name, owner := m.current(); name != testPlayerName+".instance3" || owner != testPlayerOwner {
		t.Errorf("the player is %q at %q", name, owner)
	}
	matches := bus.matched()
	for i, member := range []string{"PropertiesChanged", "Seeked", "NameOwnerChanged"} {
		if i >= len(matches) || !strings.Contains(matches[i], "member='"+member+"'") {
			t.Errorf("match rules %q, want %s's as rule %d", matches, member, i+1)
		}
	}

	bus.signal(testPlayerOwner, mprisPath, propsInterface+".PropertiesChanged", mprisPlayer, map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant("Paused")}, []string{})
	bus.signal(testPlayerOwner, mprisPath, mprisPlayer+".Seeked", int64(90_000_000))
	bus.signal("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.NameOwnerChanged", testPlayerName+".instance3", testPlayerOwner, "")
	want = []Event{
		{Kind: StatusChanged, Status: Paused, PositionMs: -1},
		{Kind: Seeked, Track: song, PositionMs: 90_000},
		{Kind: PlayerGone, PositionMs: -1},
	}
	if got := nextEvents(t, events, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("then %+v, want %+v", got, want)
	}
	// The watch ends with the bus.
	m.conn.Close()
}

// With the player not on the bus, the watch says nothing plays, then
// reads the player when its name comes.
func TestTheMPRISWatchWaitsForThePlayer(t *testing.T) {
	bus := newFakeBus()
	bus.props = map[string]dbus.Variant{"Metadata": testSong("Song"), "PlaybackStatus": dbus.MakeVariant("Paused")}
	m := NewMPRIS()
	m.conn = bus.connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}
	if got := nextEvents(t, events, 2); !reflect.DeepEqual(got, want) {
		t.Fatalf("with no player %+v, want %+v", got, want)
	}
	bus.signal("org.freedesktop.DBus", "/org/freedesktop/DBus", "org.freedesktop.DBus.NameOwnerChanged", testPlayerName, "", testPlayerOwner)
	want = []Event{
		{Kind: PlayerAppeared, PositionMs: -1},
		{Kind: TrackChanged, Track: ParseMetadata(testSong("Song")), PositionMs: -1},
		{Kind: StatusChanged, Status: Paused, PositionMs: -1},
	}
	if got := nextEvents(t, events, 3); !reflect.DeepEqual(got, want) {
		t.Fatalf("the player there %+v, want %+v", got, want)
	}
	// The watch ends with its context.
	cancel()
}

// A watch whose reader stops reading ends with its context, whatever it
// was about to send.
func TestTheMPRISWatchEndsUnread(t *testing.T) {
	bus := newFakeBus()
	bus.names[testPlayerName] = testPlayerOwner
	bus.props = map[string]dbus.Variant{"Metadata": testSong("Song"), "PlaybackStatus": dbus.MakeVariant("Playing")}
	m := NewMPRIS()
	m.conn = bus.connect(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{MPRISName: testPlayerName})
	if err != nil {
		t.Fatal(err)
	}
	nextEvents(t, events, 2)
	// One volume more than the watch holds unread.
	for i := range cap(events) + 1 {
		bus.signal(testPlayerOwner, mprisPath, propsInterface+".PropertiesChanged", mprisPlayer, map[string]dbus.Variant{"Volume": dbus.MakeVariant(float64(i) / 100)}, []string{})
	}
	timeout := time.After(10 * time.Second)
	for len(events) < cap(events) {
		select {
		case <-timeout:
			t.Fatalf("%d events unread", len(events))
		case <-time.After(time.Millisecond):
		}
	}
	// Time for the watch to take the last signal and wait to send it.
	time.Sleep(100 * time.Millisecond)
	cancel()
}

// The watch fails when the bus does: no session bus, or a match rule
// refused.
func TestTheMPRISWatchFailsWithTheBus(t *testing.T) {
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "spytify-test:")
	if _, err := NewMPRIS().Watch(context.Background(), target.Target{MPRISName: testPlayerName}); err == nil || !strings.HasPrefix(err.Error(), "D-Bus session bus: ") {
		t.Errorf("no session bus: %v", err)
	}
	bus := newFakeBus()
	bus.fail["AddMatch"] = "org.freedesktop.DBus.Error.LimitsExceeded"
	m := NewMPRIS()
	m.conn = bus.connect(t)
	var derr dbus.Error
	if _, err := m.Watch(context.Background(), target.Target{MPRISName: testPlayerName}); !errors.As(err, &derr) || derr.Name != "org.freedesktop.DBus.Error.LimitsExceeded" {
		t.Errorf("match refused: %v", err)
	}
}

// The backend connects to the session bus its address names, once.
func TestTheMPRISBackendConnectsOnce(t *testing.T) {
	bus := newFakeBus()
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", bus.listen(t))
	if runtime.GOOS == "windows" {
		// On Windows, the bus checks the cookie in the user's keyring.
		home := t.TempDir()
		t.Setenv("USERPROFILE", home)
		if err := os.MkdirAll(filepath.Join(home, ".dbus-keyrings"), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(home, ".dbus-keyrings", "org_freedesktop_general"), []byte("1 1700000000 0123456789abcdef\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	m := NewMPRIS()
	first, err := m.connect()
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	if again, err := m.connect(); again != first || err != nil {
		t.Errorf("connected again: %v", err)
	}
}

// What the player says when it is read whole, as it is.
func TestTheMPRISSnapshot(t *testing.T) {
	song := ParseMetadata(testSong("Song"))
	for _, c := range []struct {
		what  string
		props map[string]dbus.Variant
		want  []Event
	}{
		{"no answer", nil, []Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}},
		{"a position as uint64", map[string]dbus.Variant{"Metadata": testSong("Song"), "PlaybackStatus": dbus.MakeVariant("Playing"), "Position": dbus.MakeVariant(uint64(1_500_000))},
			[]Event{{Kind: TrackChanged, Track: song, PositionMs: 1500}, {Kind: StatusChanged, Status: Playing, PositionMs: 1500}}},
		{"a position that is no number", map[string]dbus.Variant{"Metadata": testSong("Song"), "PlaybackStatus": dbus.MakeVariant("Paused"), "Position": dbus.MakeVariant("soon")},
			[]Event{{Kind: TrackChanged, Track: song, PositionMs: -1}, {Kind: StatusChanged, Status: Paused, PositionMs: -1}}},
		{"a volume with no item", map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant("Stopped"), "Volume": dbus.MakeVariant(0.5)},
			[]Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}},
		{"a volume that is no number", map[string]dbus.Variant{"Metadata": testSong("Song"), "Volume": dbus.MakeVariant("loud")},
			[]Event{{Kind: TrackChanged, Track: song, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}},
	} {
		bus := newFakeBus()
		bus.props = c.props
		conn := bus.connect(t)
		m := watchedMPRIS()
		if got := m.snapshot(conn, testSignalT0); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
	}
}

// The player's bus name: the first name the target gives that the bus
// has, as it is or with an instance suffix, whose owner the bus tells.
func TestTheMPRISPlayerIsFoundOnTheBus(t *testing.T) {
	for _, c := range []struct {
		what      string
		names     map[string]string
		fail      map[string]string
		wantName  string
		wantOwner string
		wantErr   error
	}{
		{"its name", map[string]string{"org.mpris.MediaPlayer2.player": ":1.9"}, nil, "org.mpris.MediaPlayer2.player", ":1.9", nil},
		{"an instance", map[string]string{"org.mpris.MediaPlayer2.player.instance7": ":1.9"}, nil, "org.mpris.MediaPlayer2.player.instance7", ":1.9", nil},
		{"a name it only starts", map[string]string{"org.mpris.MediaPlayer2.player2": ":1.9"}, nil, "", "", ErrNoPlayer},
		{"the first name with no owner", map[string]string{"org.mpris.MediaPlayer2.first": "", "org.mpris.MediaPlayer2.player": ":1.9"},
			map[string]string{"GetNameOwner org.mpris.MediaPlayer2.first": "org.freedesktop.DBus.Error.NameHasNoOwner"}, "org.mpris.MediaPlayer2.player", ":1.9", nil},
		{"none", nil, nil, "", "", ErrNoPlayer},
	} {
		bus := newFakeBus()
		for n, o := range c.names {
			bus.names[n] = o
		}
		for k, v := range c.fail {
			bus.fail[k] = v
		}
		m := NewMPRIS()
		m.conn = bus.connect(t)
		m.Target(target.Target{ProcessNames: []string{"First", "Player.exe"}})
		_, err := m.player()
		if !errors.Is(err, c.wantErr) {
			t.Errorf("%s: %v, want %v", c.what, err, c.wantErr)
		}
		if name, owner := m.current(); name != c.wantName || owner != c.wantOwner {
			t.Errorf("%s: the player is %q at %q, want %q at %q", c.what, name, owner, c.wantName, c.wantOwner)
		}
	}
	// The bus not listing its names.
	bus := newFakeBus()
	bus.fail["ListNames"] = "org.freedesktop.DBus.Error.Failed"
	m := NewMPRIS()
	m.conn = bus.connect(t)
	m.Target(target.Target{MPRISName: testPlayerName})
	var derr dbus.Error
	if _, err := m.player(); !errors.As(err, &derr) || derr.Name != "org.freedesktop.DBus.Error.Failed" {
		t.Errorf("no names: %v", err)
	}
	// No player to look for: the bus is not asked, so its failing does not
	// show.
	m = NewMPRIS()
	bus = newFakeBus()
	bus.fail["ListNames"] = "org.freedesktop.DBus.Error.Failed"
	m.conn = bus.connect(t)
	m.Target(target.Target{BundleID: "com.example.player"})
	if _, err := m.player(); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("no player named: %v", err)
	}
}
