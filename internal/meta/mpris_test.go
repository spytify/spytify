package meta

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func TestParseMetadata(t *testing.T) {
	md := dbus.MakeVariant(map[string]dbus.Variant{
		"mpris:trackid":        dbus.MakeVariant(dbus.ObjectPath("/com/vendor/track/abc")),
		"mpris:length":         dbus.MakeVariant(uint64(243_000_000)),
		"xesam:title":          dbus.MakeVariant("Song (feat. Guest)"),
		"xesam:artist":         dbus.MakeVariant([]string{"Artist", " ", "Guest"}),
		"xesam:album":          dbus.MakeVariant("Album"),
		"xesam:albumArtist":    dbus.MakeVariant([]string{"Artist"}),
		"xesam:trackNumber":    dbus.MakeVariant(int32(4)),
		"xesam:discNumber":     dbus.MakeVariant(int32(1)),
		"mpris:artUrl":         dbus.MakeVariant("https://img.example/cover.jpg"),
		"xesam:url":            dbus.MakeVariant("https://open.example/track/abc"),
		"xesam:contentCreated": dbus.MakeVariant("2011-10-14T00:00:00"),
	})
	got := ParseMetadata(md)
	want := TrackInfo{
		ID: "/com/vendor/track/abc", Title: "Song (feat. Guest)", Artists: []string{"Artist", "Guest"},
		Album: "Album", AlbumArtists: []string{"Artist"}, TrackNumber: 4, DiscNumber: 1, Year: 2011,
		LengthMs: 243_000, ArtURL: "https://img.example/cover.jpg", URL: "https://open.example/track/abc",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got  %+v\nwant %+v", got, want)
	}
}

func TestParseMetadataVariants(t *testing.T) {
	got := ParseMetadata(dbus.MakeVariant(map[string]dbus.Variant{
		"mpris:length": dbus.MakeVariant(int64(5_000_000)),
		"xesam:artist": dbus.MakeVariant("Single Artist"),
		"mpris:artUrl": dbus.MakeVariant("javascript:alert(1)"),
	}))
	if got.ID != "" || got.LengthMs != 5000 || !reflect.DeepEqual(got.Artists, []string{"Single Artist"}) || got.ArtURL != "" {
		t.Fatalf("got %+v", got)
	}
	// NoTrack with the ended item's fields left over is no track at all.
	ended := ParseMetadata(dbus.MakeVariant(map[string]dbus.Variant{
		"mpris:trackid": dbus.MakeVariant(dbus.ObjectPath("/org/mpris/MediaPlayer2/TrackList/NoTrack")),
		"xesam:title":   dbus.MakeVariant("Basic Three"),
		"mpris:length":  dbus.MakeVariant(int64(4_500_000)),
	}))
	if !ended.Empty() {
		t.Fatalf("NoTrack parsed as %+v", ended)
	}
	if empty := ParseMetadata(dbus.MakeVariant("not a map")); !empty.Empty() {
		t.Fatalf("garbage metadata parsed as %+v", empty)
	}
}

func TestParseStatus(t *testing.T) {
	for in, want := range map[string]Status{"Playing": Playing, "Paused": Paused, "Stopped": Stopped, "": Stopped} {
		if got := parseStatus(dbus.MakeVariant(in)); got != want {
			t.Errorf("parseStatus(%q) = %v", in, got)
		}
	}
}

// A player that restates where it is, when its window comes back or near
// an item's end, has not jumped; a seek and a restart still count.
func TestSeekedOnlyWhenThePositionJumps(t *testing.T) {
	const owner = ":1.42"
	m := NewMPRIS()
	m.setOwner("org.mpris.MediaPlayer2.player", owner)
	changed := func(props map[string]dbus.Variant) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: propsInterface + ".PropertiesChanged", Body: []any{mprisPlayer, props, []string{}}}
	}
	seeked := func(ms int64) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: mprisPlayer + ".Seeked", Body: []any{ms * 1000}}
	}
	metadata := func(art string) dbus.Variant {
		return dbus.MakeVariant(map[string]dbus.Variant{
			"mpris:trackid": dbus.MakeVariant(dbus.ObjectPath("/track/1")),
			"mpris:length":  dbus.MakeVariant(uint64(300_000_000)),
			"xesam:title":   dbus.MakeVariant("Song"),
			"mpris:artUrl":  dbus.MakeVariant(art),
		})
	}
	status := func(s string) map[string]dbus.Variant {
		return map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant(s)}
	}
	t0 := time.Unix(1_700_000_000, 0)
	m.handle(nil, changed(map[string]dbus.Variant{"Metadata": metadata("https://img.example/a.jpg"), "PlaybackStatus": dbus.MakeVariant("Playing")}), t0)
	song, withArt := ParseMetadata(metadata("https://img.example/a.jpg")), ParseMetadata(metadata("https://img.example/b.jpg"))
	for _, st := range []struct {
		what string
		at   time.Duration
		sig  *dbus.Signal
		want []Event
	}{
		{"the window comes back 48 s in", 48 * time.Second, seeked(49_167), nil},
		{"a seek forward", 60 * time.Second, seeked(120_000), []Event{{Kind: Seeked, Track: song, PositionMs: 120_000}}},
		{"said again after the seek", 90 * time.Second, seeked(150_400), nil},
		{"paused", 100 * time.Second, changed(status("Paused")), []Event{{Kind: StatusChanged, Status: Paused, PositionMs: -1}}},
		{"said again while paused", 130 * time.Second, seeked(160_000), nil},
		{"played again", 140 * time.Second, changed(status("Playing")), []Event{{Kind: StatusChanged, Status: Playing, PositionMs: -1}}},
		{"another cover, the same item", 150 * time.Second, changed(map[string]dbus.Variant{"Metadata": metadata("https://img.example/b.jpg")}), []Event{{Kind: TrackChanged, Track: withArt, PositionMs: -1}}},
		{"said again near the end", 278 * time.Second, seeked(298_000), nil},
		{"started over", 280 * time.Second, seeked(300), []Event{{Kind: TrackChanged, Track: withArt, PositionMs: 300, Restart: true}}},
	} {
		if got := m.handle(nil, st.sig, t0.Add(st.at)); !reflect.DeepEqual(got, st.want) {
			t.Errorf("%s: got %+v, want %+v", st.what, got, st.want)
		}
	}
}

// #812: a track barely begun, started over, comes back within the seek
// slack of where it was. Asked by Spytify while it plays, that jump is the
// restart; not asked, or asked while paused, it stays a position restated.
func TestARestartSpytifyAskedIsSeenHoweverShort(t *testing.T) {
	const owner = ":1.42"
	changed := func(props map[string]dbus.Variant) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: propsInterface + ".PropertiesChanged", Body: []any{mprisPlayer, props, []string{}}}
	}
	seeked := func(ms int64) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: mprisPlayer + ".Seeked", Body: []any{ms * 1000}}
	}
	metadata := dbus.MakeVariant(map[string]dbus.Variant{
		"mpris:trackid": dbus.MakeVariant(dbus.ObjectPath("/track/1")),
		"mpris:length":  dbus.MakeVariant(uint64(88_000_000)),
		"xesam:title":   dbus.MakeVariant("Last Hours"),
	})
	song := ParseMetadata(metadata)
	restart := []Event{{Kind: TrackChanged, Track: song, PositionMs: 2, Restart: true}}
	t0 := time.Unix(1_700_000_000, 0)
	for _, c := range []struct {
		what   string
		status string
		ask    time.Duration // after t0, -1 for none
		at     time.Duration
		want   []Event
	}{
		{"asked while playing", "Playing", 900 * time.Millisecond, 980 * time.Millisecond, restart},
		{"asked, the player 920 ms late", "Playing", 900 * time.Millisecond, 1820 * time.Millisecond, restart},
		{"not asked", "Playing", -1, 980 * time.Millisecond, nil},
		{"asked while paused", "Paused", 900 * time.Millisecond, 980 * time.Millisecond, nil},
	} {
		m := NewMPRIS()
		m.setOwner("org.mpris.MediaPlayer2.player", owner)
		m.handle(nil, changed(map[string]dbus.Variant{"Metadata": metadata, "PlaybackStatus": dbus.MakeVariant(c.status)}), t0)
		if c.ask >= 0 {
			m.ask.arm(t0.Add(c.ask))
		}
		if got := m.handle(nil, seeked(2), t0.Add(c.at)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: got %+v, want %+v", c.what, got, c.want)
		}
	}

	// Asked, then paused 5 s at the start before playing: the ask is
	// over, and the jump back is a position restated again.
	m := NewMPRIS()
	m.setOwner("org.mpris.MediaPlayer2.player", owner)
	m.handle(nil, changed(map[string]dbus.Variant{"Metadata": metadata, "PlaybackStatus": dbus.MakeVariant("Paused")}), t0)
	m.ask.arm(t0)
	m.handle(nil, changed(map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant("Playing")}), t0.Add(5*time.Second))
	if got := m.handle(nil, seeked(2), t0.Add(5980*time.Millisecond)); got != nil {
		t.Errorf("asked too long ago: got %+v", got)
	}
}

// MPRIS's Volume is reported from PropertiesChanged, with an item loaded.
func TestMPRISReportsTheVolume(t *testing.T) {
	const owner = ":1.42"
	m := NewMPRIS()
	m.setOwner("org.mpris.MediaPlayer2.player", owner)
	changed := func(props map[string]dbus.Variant) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: propsInterface + ".PropertiesChanged", Body: []any{mprisPlayer, props, []string{}}}
	}
	volume := func(v float64) map[string]dbus.Variant { return map[string]dbus.Variant{"Volume": dbus.MakeVariant(v)} }
	at := time.Unix(1_700_000_000, 0)
	if got := m.handle(nil, changed(volume(0.5)), at); got != nil {
		t.Errorf("with no item: %+v", got)
	}
	song := dbus.MakeVariant(map[string]dbus.Variant{"mpris:trackid": dbus.MakeVariant(dbus.ObjectPath("/track/1")), "xesam:title": dbus.MakeVariant("Song")})
	m.handle(nil, changed(map[string]dbus.Variant{"Metadata": song}), at)
	if got, want := m.handle(nil, changed(volume(0.5)), at), []Event{{Kind: VolumeChanged, Volume: 0.5, PositionMs: -1}}; !reflect.DeepEqual(got, want) {
		t.Errorf("lowered: %+v, want %+v", got, want)
	}
	if got := m.handle(nil, changed(map[string]dbus.Variant{"Volume": dbus.MakeVariant("loud")}), at); got != nil {
		t.Errorf("not a number: %+v", got)
	}
}

// A track paused a moment in when the session starts, then played again
// from its start in the player's own window (#812). Under 2 s in, the fall
// is within the seek slack, but it lands behind the position the player
// gave, which a player saying again where it is never does: it is a
// restart, as further in. Back by no more than restartBackMs, or to where
// it was, it is nothing.
func TestAFallBehindWhereThePlayerSaidIsARestart(t *testing.T) {
	const owner = ":1.42"
	changed := func(props map[string]dbus.Variant) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: propsInterface + ".PropertiesChanged", Body: []any{mprisPlayer, props, []string{}}}
	}
	seeked := func(us int64) *dbus.Signal {
		return &dbus.Signal{Sender: owner, Name: mprisPlayer + ".Seeked", Body: []any{us}}
	}
	status := func(s string) *dbus.Signal {
		return changed(map[string]dbus.Variant{"PlaybackStatus": dbus.MakeVariant(s)})
	}
	metadata := dbus.MakeVariant(map[string]dbus.Variant{
		"mpris:trackid": dbus.MakeVariant(dbus.ObjectPath("/track/5")),
		"mpris:length":  dbus.MakeVariant(uint64(88_000_000)),
		"xesam:title":   dbus.MakeVariant("Last Hours"),
	})
	song := ParseMetadata(metadata)
	t0 := time.Unix(1_700_000_000, 0)
	// restarts is what the events say: "restart", "" for nothing, or
	// the events themselves. A seek is an error.
	restarts := func(t *testing.T, what string, got []Event) string {
		var out []Event
		for _, e := range got {
			if e.Kind == Seeked {
				t.Errorf("%s: a seek %+v", what, e)
			}
			if e.Kind == TrackChanged {
				out = append(out, e)
			}
		}
		if len(out) == 0 {
			return ""
		}
		if len(out) == 1 && out[0].Restart && out[0].Track.Title == song.Title {
			return "restart"
		}
		return fmt.Sprintf("%+v", out)
	}
	for _, c := range []struct {
		pausedAt, toUs int64
		want           string
	}{
		{400, 2000, "restart"}, {980, 2000, "restart"}, {1900, 2000, "restart"},
		{2100, 2000, "restart"}, {5885, 2000, "restart"},
		{200, 2000, ""}, {980, 980_000, ""}, {1400, 1_300_000, ""},
	} {
		for _, playedFirst := range []bool{false, true} {
			m := NewMPRIS()
			m.setOwner("org.mpris.MediaPlayer2.player", owner)
			// As the snapshot at the session's start: paused pausedAt ms in.
			m.mu.Lock()
			m.last, m.clock = song, posClock{ms: c.pausedAt, at: t0}
			m.mu.Unlock()
			at := t0.Add(3 * time.Second)
			var got []Event
			if playedFirst {
				got = append(got, m.handle(nil, status("Playing"), at)...)
				got = append(got, m.handle(nil, seeked(c.toUs), at.Add(30*time.Millisecond))...)
			} else {
				got = append(got, m.handle(nil, seeked(c.toUs), at)...)
				got = append(got, m.handle(nil, status("Playing"), at.Add(30*time.Millisecond))...)
			}
			what := fmt.Sprintf("paused at %d ms, back to %d µs, played first %v", c.pausedAt, c.toUs, playedFirst)
			if r := restarts(t, what, got); r != c.want {
				t.Errorf("%s: %q, want %q", what, r, c.want)
			}
		}
	}

	// Where the clock only reckons the item stands, at a pause, it may be
	// ahead of the player, which may then say a little less: no restart.
	m := NewMPRIS()
	m.setOwner("org.mpris.MediaPlayer2.player", owner)
	m.handle(nil, changed(map[string]dbus.Variant{"Metadata": metadata, "PlaybackStatus": dbus.MakeVariant("Playing")}), t0)
	m.handle(nil, status("Paused"), t0.Add(1400*time.Millisecond))
	if r := restarts(t, "reckoned", m.handle(nil, seeked(900_000), t0.Add(3*time.Second))); r != "" {
		t.Errorf("1400 ms reckoned at the pause, the player at 900 ms: %q, want nothing", r)
	}
	// Given by the player, the same fall is a restart.
	m.handle(nil, seeked(1_400_000), t0.Add(4*time.Second))
	if r := restarts(t, "said", m.handle(nil, seeked(900_000), t0.Add(5*time.Second))); r != "restart" {
		t.Errorf("1400 ms said by the player, then 900 ms: %q, want a restart", r)
	}
}
