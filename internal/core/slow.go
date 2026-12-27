package core

import (
	"sync/atomic"
	"time"
)

// slowAfter is how long a step of the recorder's start, or of core.info,
// runs before the log says the recorder is still in it. The window judges
// a start that has not answered in 15 s failed and reports what the
// recorder wrote meanwhile: a step named there is what the start waited
// on, such as an output folder on a network path or on a drive waking up
// (SPYTIFY-6).
const slowAfter = 3 * time.Second

// slowAfterInTests is a shorter slowAfter, in nanoseconds, that tests set;
// 0 for none. Atomic: steps of other tests' sessions may be running.
var slowAfterInTests atomic.Int64

// SlowStep runs f. Once f has run for slowAfter, the log says the recorder
// is still in step; when f returns, how long it took. step is a short id
// the window's launch log carries, such as "temp-sweep"; what says it in
// words. A step quicker than slowAfter logs nothing.
func SlowStep(log *Logger, step, what string, f func()) {
	after := slowAfter
	if d := slowAfterInTests.Load(); d > 0 {
		after = time.Duration(d)
	}
	start := time.Now()
	said := make(chan struct{})
	t := time.AfterFunc(after, func() {
		log.Infof("still in %s after %s: %s", step, after, what)
		close(said)
	})
	f()
	if t.Stop() {
		return
	}
	// Its "still in" line first, even when f returned as it was written.
	<-said
	log.Infof("%s took %s: %s", step, time.Since(start).Round(100*time.Millisecond), what)
}
