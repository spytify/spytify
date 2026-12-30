package meta

import (
	"time"

	"github.com/godbus/dbus/v5"
)

// volumeEvent is the VolumeChanged of an MPRIS Volume property, none for a
// value that is not a number.
func volumeEvent(v dbus.Variant) []Event {
	f, ok := v.Value().(float64)
	if !ok {
		return nil
	}
	return []Event{{Kind: VolumeChanged, Volume: f, PositionMs: -1}}
}

func (m *MPRIS) handle(conn *dbus.Conn, sig *dbus.Signal, at time.Time) []Event {
	switch sig.Name {
	case "org.freedesktop.DBus.NameOwnerChanged":
		if len(sig.Body) != 3 {
			return nil
		}
		name, _ := sig.Body[0].(string)
		newOwner, _ := sig.Body[2].(string)
		if !m.matches(name) {
			return nil
		}
		if newOwner == "" {
			if cur, _ := m.current(); cur == name {
				m.setOwner("", "")
				return []Event{{Kind: PlayerGone, PositionMs: -1}}
			}
			return nil
		}
		m.setOwner(name, newOwner)
		return append([]Event{{Kind: PlayerAppeared, PositionMs: -1}}, m.snapshot(conn, at)...)
	case mprisPlayer + ".Seeked":
		if _, owner := m.current(); owner == "" || sig.Sender != owner || len(sig.Body) < 1 {
			return nil
		}
		us, _ := toInt64(sig.Body[0])
		ms := us / 1000
		m.mu.Lock()
		last := m.last
		want := m.clock.read(at)
		said := m.clock.said()
		asked := m.clock.playing && m.ask.made(at, ms, want)
		m.clock.ms, m.clock.at, m.clock.reckoned = ms, at, false
		m.mu.Unlock()
		if last.Empty() {
			return nil
		}
		if asked {
			return []Event{{Kind: TrackChanged, Track: last, PositionMs: ms, Restart: true}}
		}
		// Some players restate where they are, when their window comes back
		// for one: a position where the clock says is no jump.
		if want >= 0 && ms-want <= seekSlackMs && want-ms <= seekSlackMs {
			// But a player saying again where it is never says less than it
			// said last: back to the start, behind that, the item started over
			// when it had barely played, as a track paused just after it began
			// and played again from its start (#812).
			if ms < restartToMs && said >= 0 && said-ms > restartBackMs {
				return []Event{{Kind: TrackChanged, Track: last, PositionMs: ms, Restart: true}}
			}
			return nil
		}
		if us < 1_500_000 {
			return []Event{{Kind: TrackChanged, Track: last, PositionMs: ms, Restart: true}}
		}
		return []Event{{Kind: Seeked, Track: last, PositionMs: ms}}
	case propsInterface + ".PropertiesChanged":
		if _, owner := m.current(); owner == "" || sig.Sender != owner || len(sig.Body) < 2 {
			return nil
		}
		iface, _ := sig.Body[0].(string)
		if iface != mprisPlayer {
			return nil
		}
		changed, _ := sig.Body[1].(map[string]dbus.Variant)
		var invalidated []string
		if len(sig.Body) > 2 {
			invalidated, _ = sig.Body[2].([]string)
		}
		var out []Event
		md, hasMeta := changed["Metadata"]
		st, hasStatus := changed["PlaybackStatus"]
		for _, k := range invalidated {
			if k == "Metadata" || k == "PlaybackStatus" {
				return m.snapshot(conn, at)
			}
		}
		if hasMeta {
			info := ParseMetadata(md)
			m.mu.Lock()
			changedItem := !equalInfo(info, m.last)
			if !sameItem(info, m.last) {
				// A new item starts at its beginning.
				m.clock.ms, m.clock.at, m.clock.reckoned = 0, at, false
			}
			m.last = info
			m.mu.Unlock()
			if changedItem {
				out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: -1})
			}
		}
		if hasStatus {
			status := parseStatus(st)
			m.mu.Lock()
			if ms := m.clock.read(at); ms >= 0 {
				m.clock.reckoned = m.clock.reckoned || m.clock.playing
				m.clock.ms, m.clock.at = ms, at
			}
			m.clock.playing = status == Playing
			m.mu.Unlock()
			out = append(out, Event{Kind: StatusChanged, Status: status, PositionMs: -1})
		}
		if v, ok := changed["Volume"]; ok {
			m.mu.Lock()
			loaded := !m.last.Empty()
			m.mu.Unlock()
			if loaded {
				out = append(out, volumeEvent(v)...)
			}
		}
		return out
	}
	return nil
}

// posClock is the item's position as the player last told it, and whether
// it runs.
type posClock struct {
	ms      int64
	at      time.Time
	playing bool
	// reckoned is when ms is the clock's own reading, taken as the status
	// changed while it ran, rather than a position the player gave.
	reckoned bool
}

// read is where the clock says the item stands at t, or -1 when it does not
// know.
func (c posClock) read(t time.Time) int64 {
	if c.ms < 0 || c.at.IsZero() {
		return -1
	}
	if c.playing {
		return c.ms + t.Sub(c.at).Milliseconds()
	}
	return c.ms
}

// said is the last position the player gave, or -1 when the clock only
// reckoned it since.
func (c posClock) said() int64 {
	if c.reckoned || c.at.IsZero() {
		return -1
	}
	return c.ms
}
