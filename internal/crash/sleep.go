package crash

import (
	"strconv"
	"time"
)

// sleptGap is how much further the wall clock may move than the program's
// own clock between two writes of the vitals before the computer is taken
// to have slept: the program's clock stands still while it sleeps, the
// wall clock does not.
const sleptGap = time.Minute

// lastSleep is the computer's last sleep, as the writes of the vitals see
// it. It runs on the goroutine that writes them.
type lastSleep struct {
	prevWall  time.Time
	prevAwake time.Duration
	// woke is the first write after the sleep: the ticker that runs the
	// writes waits out what was left of its minute, so the computer woke
	// a minute before at most.
	woke  time.Time
	slept time.Duration
}

// tick takes a write's wall time, its monotonic reading stripped, and how
// long the program had run by its own clock.
func (s *lastSleep) tick(wall time.Time, awake time.Duration) {
	if !s.prevWall.IsZero() {
		if slept := wall.Sub(s.prevWall) - (awake - s.prevAwake); slept > sleptGap {
			s.woke, s.slept = wall, slept
		}
	}
	s.prevWall, s.prevAwake = wall, awake
}

// vitals says when the first write after the last sleep ran and how long
// the computer slept; nothing when it has not slept since the program
// started.
func (s *lastSleep) vitals() map[string]string {
	if s.woke.IsZero() {
		return nil
	}
	return map[string]string{
		"woke_at": strconv.FormatInt(s.woke.Unix(), 10),
		"slept_s": strconv.FormatInt(int64(s.slept/time.Second), 10),
	}
}
