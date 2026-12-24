package crash

import (
	"strconv"
	"time"
)

// sleptGap is how much longer than vitalsEvery the wall clock may say the
// goroutine that writes the vitals waited for its ticker before the
// computer is taken to have slept.
const sleptGap = time.Minute

// lastSleep is the computer's last sleep, as the goroutine that writes the
// vitals sees it: a wait for its ticker that lasted much longer by the
// wall clock than the minute the ticker counts. The ticker counts by the
// program's own clock, which stands still while the computer sleeps on
// macOS and Linux and counts the sleep on Windows. Either way, the wait
// ends at the first tick after the computer woke, a minute after at most,
// and the wall clock counted the sleep. It runs on the goroutine that
// writes the vitals.
type lastSleep struct {
	woke  time.Time
	slept time.Duration
}

// waited takes a wait for the ticker, from the end of a write to the clock
// read once the tick came: the tick's own time is when it fell due by the
// program's clock, which on Windows counts the sleep, so it would hide it.
// The wait is measured by the wall clock alone (Round(0)), as the
// program's clock leaves the sleep out on macOS and Linux. The computer
// slept for the wait less the ticker's minute, give or take that minute,
// as it may have gone to sleep anywhere in it.
func (s *lastSleep) waited(from, to time.Time) {
	if gap := to.Round(0).Sub(from); gap > vitalsEvery+sleptGap {
		s.woke, s.slept = to, gap-vitalsEvery
	}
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
