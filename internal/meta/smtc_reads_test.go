package meta

import (
	"testing"
	"time"
)

// A SessionWatch reads a media session as the Windows watch does, through
// its poller and tracker. With no session, nothing plays. A player that
// stands at an item's start, saying it plays and dating a report at 0:00
// every 4.5 s, is read as the item started over at each report: by the
// clock it was 4.5 s in. The reports alone cannot tell it from a player
// sent back to 0:00 that soon; the session, which hears whether any of the
// item played, tells them apart.
func TestASessionWatchReadsAPlayerStandingAtTheStartAsStartingOver(t *testing.T) {
	w := NewSessionWatch()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	evs := w.Read(t0, nil)
	if len(evs) != 2 || evs[0].Kind != TrackChanged || !evs[0].Track.Empty() || evs[1].Kind != StatusChanged || evs[1].Status != Stopped {
		t.Fatalf("with no session the watch made %+v, want nothing playing, stopped", evs)
	}
	named, restarts := 0, 0
	for at := 250 * time.Millisecond; at <= 10*time.Second; at += 250 * time.Millisecond {
		updated := t0.Add(at - (at-250*time.Millisecond)%(4500*time.Millisecond))
		r := &SessionRead{Status: "playing", Updated: updated, Length: 29 * time.Second, Title: "Listen", Artist: "Sponsor"}
		for _, e := range w.Read(t0.Add(at), r) {
			switch {
			case e.Kind != TrackChanged:
			case e.Restart:
				restarts++
			default:
				named++
			}
		}
	}
	if named != 1 || restarts != 2 {
		t.Errorf("the item named %d times and started over %d, want 1 and 2", named, restarts)
	}
}
