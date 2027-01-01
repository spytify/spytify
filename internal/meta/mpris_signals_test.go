package meta

import (
	"reflect"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/target"
)

const (
	testPlayerName  = "org.mpris.MediaPlayer2.player"
	testPlayerOwner = ":1.42"
)

var testSignalT0 = time.Unix(1_700_000_000, 0)

// testSong is the item the player's metadata names.
func testSong(title string) dbus.Variant {
	return dbus.MakeVariant(map[string]dbus.Variant{
		"mpris:trackid": dbus.MakeVariant(dbus.ObjectPath("/track/" + title)),
		"mpris:length":  dbus.MakeVariant(int64(200_000_000)),
		"xesam:title":   dbus.MakeVariant(title),
	})
}

// watchedMPRIS is the backend once it found the player on the bus.
func watchedMPRIS() *MPRIS {
	m := NewMPRIS()
	m.Target(target.Target{MPRISName: testPlayerName})
	m.setOwner(testPlayerName, testPlayerOwner)
	return m
}

func ownerChanged(name, old, owner string) *dbus.Signal {
	return &dbus.Signal{Sender: "org.freedesktop.DBus", Name: "org.freedesktop.DBus.NameOwnerChanged", Body: []any{name, old, owner}}
}

func seekedBy(sender string, us int64) *dbus.Signal {
	return &dbus.Signal{Sender: sender, Name: mprisPlayer + ".Seeked", Body: []any{us}}
}

func propsBy(sender, iface string, changed map[string]dbus.Variant, invalidated ...string) *dbus.Signal {
	if invalidated == nil {
		invalidated = []string{}
	}
	return &dbus.Signal{Sender: sender, Name: propsInterface + ".PropertiesChanged", Body: []any{iface, changed, invalidated}}
}

// The player's name coming and going on the bus, as it is: its own name
// or one with an instance suffix, and no other.
func TestTheMPRISNameOwnerChanges(t *testing.T) {
	song := ParseMetadata(testSong("Song"))
	appeared := []Event{
		{Kind: PlayerAppeared, PositionMs: -1},
		{Kind: TrackChanged, Track: song, PositionMs: 5000},
		{Kind: StatusChanged, Status: Playing, PositionMs: 5000},
		{Kind: VolumeChanged, Volume: 0.5, PositionMs: -1},
	}
	for _, c := range []struct {
		what      string
		sig       *dbus.Signal
		want      []Event
		wantName  string
		wantOwner string
	}{
		{"a signal with two values", &dbus.Signal{Sender: "org.freedesktop.DBus", Name: "org.freedesktop.DBus.NameOwnerChanged", Body: []any{testPlayerName, testPlayerOwner}}, nil, testPlayerName, testPlayerOwner},
		{"another player gone", ownerChanged("org.mpris.MediaPlayer2.other", ":1.7", ""), nil, testPlayerName, testPlayerOwner},
		{"a name the player's only starts", ownerChanged(testPlayerName+"2", ":1.7", ""), nil, testPlayerName, testPlayerOwner},
		{"the player gone", ownerChanged(testPlayerName, testPlayerOwner, ""), []Event{{Kind: PlayerGone, PositionMs: -1}}, "", ""},
		{"another instance of the player gone", ownerChanged(testPlayerName+".instance2", ":1.7", ""), nil, testPlayerName, testPlayerOwner},
		{"the player back", ownerChanged(testPlayerName, "", ":1.43"), appeared, testPlayerName, ":1.43"},
		{"another instance of the player there", ownerChanged(testPlayerName+".instance2", "", ":1.44"), appeared, testPlayerName + ".instance2", ":1.44"},
		{"another player there", ownerChanged("org.mpris.MediaPlayer2.other", "", ":1.7"), nil, testPlayerName, testPlayerOwner},
		{"a name the player's only starts there", ownerChanged(testPlayerName+"2", "", ":1.7"), nil, testPlayerName, testPlayerOwner},
	} {
		bus := newFakeBus()
		bus.props = map[string]dbus.Variant{
			"Metadata":       testSong("Song"),
			"PlaybackStatus": dbus.MakeVariant("Playing"),
			"Position":       dbus.MakeVariant(int64(5_000_000)),
			"Volume":         dbus.MakeVariant(0.5),
		}
		conn := bus.connect(t)
		m := watchedMPRIS()
		if got := m.handle(conn, c.sig, testSignalT0); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
		if name, owner := m.current(); name != c.wantName || owner != c.wantOwner {
			t.Errorf("%s: the player is %q at %q, want %q at %q", c.what, name, owner, c.wantName, c.wantOwner)
		}
	}
}

// A Seeked signal, rule by rule, as it is: from the player only, with an
// item; a restart Spytify asked for while it plays; a position said again
// within 2 s of where the clock says, unless it falls behind what the
// player said near the start (#812); a jump under 1.5 s in is a restart,
// any other a seek.
func TestTheMPRISSeekedRules(t *testing.T) {
	song := ParseMetadata(testSong("Song"))
	restart := func(ms int64) []Event {
		return []Event{{Kind: TrackChanged, Track: song, PositionMs: ms, Restart: true}}
	}
	seek := func(ms int64) []Event { return []Event{{Kind: Seeked, Track: song, PositionMs: ms}} }
	// The clock as the player said it, 100 s in, playing, and as the
	// clock reckoned it at a pause.
	playing := posClock{ms: 100_000, at: testSignalT0, playing: true}
	for _, c := range []struct {
		what  string
		owner string
		last  TrackInfo
		clock posClock
		asked bool
		sig   *dbus.Signal
		want  []Event
	}{
		{"no player on the bus", "", song, playing, false, seekedBy("", 30_000_000), nil},
		{"another sender", testPlayerOwner, song, playing, false, seekedBy(":1.7", 30_000_000), nil},
		{"no position", testPlayerOwner, song, playing, false, &dbus.Signal{Sender: testPlayerOwner, Name: mprisPlayer + ".Seeked"}, nil},
		{"no item", testPlayerOwner, TrackInfo{}, playing, false, seekedBy(testPlayerOwner, 30_000_000), nil},
		{"asked while paused, far from the clock", testPlayerOwner, song, posClock{ms: 2000, at: testSignalT0, reckoned: true}, true, seekedBy(testPlayerOwner, 2000), nil},
		{"the clock unknown, 1 s in", testPlayerOwner, song, posClock{}, false, seekedBy(testPlayerOwner, 1_000_000), restart(1000)},
		{"the clock unknown, 1.5 s in", testPlayerOwner, song, posClock{}, false, seekedBy(testPlayerOwner, 1_500_000), seek(1500)},
		{"the clock with no position, 1 s in", testPlayerOwner, song, posClock{ms: -1, at: testSignalT0, playing: true}, false, seekedBy(testPlayerOwner, 1_000_000), restart(1000)},
		{"said again 2 s ahead", testPlayerOwner, song, playing, false, seekedBy(testPlayerOwner, 102_000_000), nil},
		{"2.001 s ahead", testPlayerOwner, song, playing, false, seekedBy(testPlayerOwner, 102_001_000), seek(102_001)},
		{"said again 2 s behind", testPlayerOwner, song, playing, false, seekedBy(testPlayerOwner, 98_000_000), nil},
		{"2.001 s behind", testPlayerOwner, song, playing, false, seekedBy(testPlayerOwner, 97_999_000), seek(97_999)},
		{"said again 1.5 s in, behind what it said", testPlayerOwner, song, posClock{ms: 3000, at: testSignalT0}, false, seekedBy(testPlayerOwner, 1_500_000), nil},
		{"1.499 s in, behind what it said", testPlayerOwner, song, posClock{ms: 3000, at: testSignalT0}, false, seekedBy(testPlayerOwner, 1_499_000), restart(1499)},
		{"250 ms behind what it said", testPlayerOwner, song, posClock{ms: 1250, at: testSignalT0}, false, seekedBy(testPlayerOwner, 1_000_000), nil},
		{"251 ms behind what it said", testPlayerOwner, song, posClock{ms: 1251, at: testSignalT0}, false, seekedBy(testPlayerOwner, 1_000_000), restart(1000)},
		{"behind where the clock reckoned", testPlayerOwner, song, posClock{ms: 1400, at: testSignalT0, reckoned: true}, false, seekedBy(testPlayerOwner, 900_000), nil},
		// A position below 0, as no player should give: measured as any.
		{"below 0, the clock reckoned at 0", testPlayerOwner, song, posClock{ms: 0, at: testSignalT0, reckoned: true}, false, seekedBy(testPlayerOwner, -500_000), nil},
		{"below 0, behind the 0 it said", testPlayerOwner, song, posClock{ms: 0, at: testSignalT0}, false, seekedBy(testPlayerOwner, -500_000), restart(-500)},
		{"back to 1.5 s from far on", testPlayerOwner, song, playing, false, seekedBy(testPlayerOwner, 1_500_000), seek(1500)},
		{"back to 1.499 s from far on", testPlayerOwner, song, playing, false, seekedBy(testPlayerOwner, 1_499_000), restart(1499)},
		{"asked while playing", testPlayerOwner, song, playing, true, seekedBy(testPlayerOwner, 300_000), restart(300)},
	} {
		m := watchedMPRIS()
		m.setOwner(testPlayerName, c.owner)
		m.mu.Lock()
		m.last, m.clock = c.last, c.clock
		m.mu.Unlock()
		if c.asked {
			m.ask.arm(testSignalT0)
		}
		if got := m.handle(nil, c.sig, testSignalT0); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
	}
}

// A PropertiesChanged signal, as it is: from the player only, of its
// player interface; a key invalidated reads the player again; a new item
// starts the clock at 0; the status moves the clock.
func TestTheMPRISPropertiesRules(t *testing.T) {
	song := ParseMetadata(testSong("Song"))
	paused := map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant("Paused")}
	snapshot := []Event{
		{Kind: TrackChanged, Track: ParseMetadata(testSong("Other")), PositionMs: 7000},
		{Kind: StatusChanged, Status: Paused, PositionMs: 7000},
	}
	for _, c := range []struct {
		what  string
		owner string
		sig   *dbus.Signal
		want  []Event
	}{
		{"no player on the bus", "", propsBy("", mprisPlayer, paused), nil},
		{"another sender", testPlayerOwner, propsBy(":1.7", mprisPlayer, paused), nil},
		{"one value", testPlayerOwner, &dbus.Signal{Sender: testPlayerOwner, Name: propsInterface + ".PropertiesChanged", Body: []any{mprisPlayer}}, nil},
		{"no list of keys invalidated", testPlayerOwner, &dbus.Signal{Sender: testPlayerOwner, Name: propsInterface + ".PropertiesChanged", Body: []any{mprisPlayer, paused}}, []Event{{Kind: StatusChanged, Status: Paused, PositionMs: -1}}},
		{"another interface", testPlayerOwner, propsBy(testPlayerOwner, "org.mpris.MediaPlayer2", paused), nil},
		{"the metadata invalidated", testPlayerOwner, propsBy(testPlayerOwner, mprisPlayer, paused, "Metadata"), snapshot},
		{"the status invalidated", testPlayerOwner, propsBy(testPlayerOwner, mprisPlayer, paused, "PlaybackStatus"), snapshot},
		{"the volume invalidated", testPlayerOwner, propsBy(testPlayerOwner, mprisPlayer, paused, "Volume"), []Event{{Kind: StatusChanged, Status: Paused, PositionMs: -1}}},
		{"the same item again", testPlayerOwner, propsBy(testPlayerOwner, mprisPlayer, map[string]dbus.Variant{"Metadata": testSong("Song")}), nil},
		{"a volume", testPlayerOwner, propsBy(testPlayerOwner, mprisPlayer, map[string]dbus.Variant{"Volume": dbus.MakeVariant(0.25)}), []Event{{Kind: VolumeChanged, Volume: 0.25, PositionMs: -1}}},
		{"an unknown signal", testPlayerOwner, &dbus.Signal{Sender: testPlayerOwner, Name: mprisPlayer + ".TrackListReplaced", Body: []any{}}, nil},
	} {
		bus := newFakeBus()
		bus.props = map[string]dbus.Variant{
			"Metadata":       testSong("Other"),
			"PlaybackStatus": dbus.MakeVariant("Paused"),
			"Position":       dbus.MakeVariant(int64(7_000_000)),
		}
		conn := bus.connect(t)
		m := watchedMPRIS()
		m.setOwner(testPlayerName, c.owner)
		m.mu.Lock()
		m.last, m.clock = song, posClock{ms: 10_000, at: testSignalT0, playing: true}
		m.mu.Unlock()
		if got := m.handle(conn, c.sig, testSignalT0); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
	}
}

// The clock across a pause and a play: what it reckoned at the pause stays
// its own reckoning, not a position the player said, once it plays again.
// A player saying a little less near the start is then no restart.
func TestTheMPRISClockKeepsItsReckoning(t *testing.T) {
	m := watchedMPRIS()
	status := func(s string) *dbus.Signal {
		return propsBy(testPlayerOwner, mprisPlayer, map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant(s)})
	}
	m.handle(nil, propsBy(testPlayerOwner, mprisPlayer, map[string]dbus.Variant{"Metadata": testSong("Song"), "PlaybackStatus": dbus.MakeVariant("Playing")}), testSignalT0)
	m.handle(nil, status("Paused"), testSignalT0.Add(1400*time.Millisecond))
	m.handle(nil, status("Playing"), testSignalT0.Add(3000*time.Millisecond))
	if got := m.handle(nil, seekedBy(testPlayerOwner, 900_000), testSignalT0.Add(3100*time.Millisecond)); got != nil {
		t.Errorf("900 ms after the clock reckoned 1400 ms: %+v, want nothing", got)
	}
	// A status with the clock unknown leaves it unknown.
	m = watchedMPRIS()
	m.mu.Lock()
	m.last = ParseMetadata(testSong("Song"))
	m.mu.Unlock()
	if got := m.handle(nil, status("Playing"), testSignalT0); !reflect.DeepEqual(got, []Event{{Kind: StatusChanged, Status: Playing, PositionMs: -1}}) {
		t.Errorf("status: %+v", got)
	}
	m.mu.Lock()
	clock := m.clock
	m.mu.Unlock()
	if clock.read(testSignalT0.Add(time.Second)) != -1 || clock.said() != -1 || !clock.playing {
		t.Errorf("the clock %+v, want unknown and playing", clock)
	}
}

// The clock's reading, and what the player said, as they are.
func TestThePositionClock(t *testing.T) {
	later := testSignalT0.Add(5 * time.Second)
	for _, c := range []struct {
		what       string
		c          posClock
		read, said int64
	}{
		{"unknown", posClock{}, -1, -1},
		{"no position", posClock{ms: -1, at: testSignalT0, playing: true}, -1, -1},
		{"no time", posClock{ms: 1000, playing: true}, -1, -1},
		{"playing", posClock{ms: 1000, at: testSignalT0, playing: true}, 6000, 1000},
		{"paused", posClock{ms: 1000, at: testSignalT0}, 1000, 1000},
		{"reckoned", posClock{ms: 1000, at: testSignalT0, reckoned: true}, 1000, -1},
	} {
		if got := c.c.read(later); got != c.read {
			t.Errorf("%s: read %d, want %d", c.what, got, c.read)
		}
		if got := c.c.said(); got != c.said {
			t.Errorf("%s: said %d, want %d", c.what, got, c.said)
		}
	}
}

// What makes two items equal, and the same item, as it is.
func TestTheSameItem(t *testing.T) {
	a := TrackInfo{ID: "1", Title: "Song", Artists: []string{"A", "B"}, Album: "Album", LengthMs: 200000, ArtURL: "https://img.example/1"}
	noID := a
	noID.ID = ""
	for _, c := range []struct {
		what        string
		b           TrackInfo
		equal, same bool
	}{
		{"itself", a, true, true},
		{"another id", func() TrackInfo { b := a; b.ID = "2"; return b }(), false, false},
		{"another title", func() TrackInfo { b := a; b.Title = "Other"; return b }(), false, true},
		{"another album", func() TrackInfo { b := a; b.Album = "Other"; return b }(), false, true},
		{"other artists", func() TrackInfo { b := a; b.Artists = []string{"A"}; return b }(), false, true},
		{"another length", func() TrackInfo { b := a; b.LengthMs = 1; return b }(), false, true},
		{"another cover", func() TrackInfo { b := a; b.ArtURL = ""; return b }(), false, true},
		{"another track number", func() TrackInfo { b := a; b.TrackNumber = 9; return b }(), true, true},
		{"no id", noID, false, false},
	} {
		if got := equalInfo(a, c.b); got != c.equal {
			t.Errorf("%s: equal %v, want %v", c.what, got, c.equal)
		}
		if got := sameItem(a, c.b); got != c.same {
			t.Errorf("%s: the same item %v, want %v", c.what, got, c.same)
		}
		if got := sameItem(c.b, a); got != c.same {
			t.Errorf("%s, the other way: the same item %v, want %v", c.what, got, c.same)
		}
	}
	// With no id on either side, the title, the album and the artists
	// name the item.
	for _, c := range []struct {
		what string
		b    TrackInfo
		same bool
	}{
		{"itself", noID, true},
		{"another title", func() TrackInfo { b := noID; b.Title = "Other"; return b }(), false},
		{"another album", func() TrackInfo { b := noID; b.Album = "Other"; return b }(), false},
		{"other artists", func() TrackInfo { b := noID; b.Artists = []string{"A"}; return b }(), false},
		{"another length and cover", func() TrackInfo { b := noID; b.LengthMs, b.ArtURL = 1, ""; return b }(), true},
	} {
		if got := sameItem(noID, c.b); got != c.same {
			t.Errorf("no id, %s: the same item %v, want %v", c.what, got, c.same)
		}
	}
}

// The player back on the bus before its properties can be read: no item
// and stopped, as at a watch's start. The item it then says is a new one,
// even the one it had before it went (#1107).
func TestTheMPRISPlayerBackUnread(t *testing.T) {
	bus := newFakeBus()
	bus.fail["GetAll"] = "org.freedesktop.DBus.Error.UnknownObject"
	conn := bus.connect(t)
	m := watchedMPRIS()
	song := ParseMetadata(testSong("Song"))
	playing := map[string]dbus.Variant{"Metadata": testSong("Song"), "PlaybackStatus": dbus.MakeVariant("Playing")}
	for _, step := range []struct {
		what string
		sig  *dbus.Signal
		want []Event
	}{
		{"the item", propsBy(testPlayerOwner, mprisPlayer, playing), []Event{
			{Kind: TrackChanged, Track: song, PositionMs: -1},
			{Kind: StatusChanged, Status: Playing, PositionMs: -1},
		}},
		{"the player gone", ownerChanged(testPlayerName, testPlayerOwner, ""), []Event{{Kind: PlayerGone, PositionMs: -1}}},
		{"the player back, unread", ownerChanged(testPlayerName, "", ":1.43"), []Event{
			{Kind: PlayerAppeared, PositionMs: -1},
			{Kind: TrackChanged, PositionMs: -1},
			{Kind: StatusChanged, Status: Stopped, PositionMs: -1},
		}},
		{"the same item playing", propsBy(":1.43", mprisPlayer, playing), []Event{
			{Kind: TrackChanged, Track: song, PositionMs: -1},
			{Kind: StatusChanged, Status: Playing, PositionMs: -1},
		}},
	} {
		if got := m.handle(conn, step.sig, testSignalT0); !reflect.DeepEqual(got, step.want) {
			t.Errorf("%s: %+v, want %+v", step.what, got, step.want)
		}
	}
}
