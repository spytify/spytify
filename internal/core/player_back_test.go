package core

import (
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/pkg/proto"
)

// A player whose media session went away and came back is found again as
// at a session's start. On Windows its audio service hung for a minute:
// the session went, the take ended unfinished, and the player came back
// paused 2:35 into the same track. Back mid-way, the track is already
// playing: no take starts there, and the window offers to record it from
// the start, as for a track already playing at Record. Back at its start,
// it is recorded.
func TestAPlayerThatComesBackIsFoundAsAtTheStart(t *testing.T) {
	long := info("/x/l", "Long", 10000)
	for _, c := range []struct {
		name  string
		posMs int64
		takes int
	}{
		{"mid-way", 3000, 1},
		{"at its start", 0, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, nil, SessionOptions{})
			r.status(meta.Playing)
			r.track(long, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.send(meta.Event{Kind: meta.PlayerGone, PositionMs: -1})
			r.quiet(1000)
			r.send(meta.Event{Kind: meta.PlayerAppeared, PositionMs: -1})
			r.track(long, c.posMs)
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Playing)
			if c.posMs == 0 {
				r.rewind(1)
			}
			r.sound(1, 2000)
			st := r.s.Status()
			r.sound(1, 10000-c.posMs-2000)
			r.track(trackB, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
			got := r.result(c.name)
			takes := 0
			for _, l := range r.lines() {
				if strings.HasPrefix(l, "started ") && strings.Contains(l, `"Long"`) {
					takes++
				}
			}
			if takes != c.takes {
				t.Errorf("Long has %d takes, want %d:\n%s", takes, c.takes, got)
			}
			mid := c.posMs > 0
			if waits := st.State == proto.StateWaiting && st.Track == nil; waits != mid {
				t.Errorf("back at %d ms, playing, the session is %s with track %v; waiting with none: %v, want %v", c.posMs, st.State, st.Track, waits, mid)
			}
			if said := strings.Contains(got, `"Long" is already playing`); said != mid {
				t.Errorf("back at %d ms, said already playing: %v, want %v", c.posMs, said, mid)
			}
			if !strings.Contains(got, `job t-002 "B"`) && !strings.Contains(got, `job t-003 "B"`) {
				t.Errorf("B was not saved:\n%s", got)
			}
		})
	}
}
