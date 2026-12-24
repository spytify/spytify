package crash

import (
	"path/filepath"
	"strconv"
	"testing"
	"time"
	"unsafe"
)

// afterSleep is from moved on by wall on the wall clock and by awake alone
// on the program's own clock, as time.Now reads after a sleep on macOS and
// Linux, where the program's clock stands still while the computer sleeps.
// No function of package time makes such a time. This one moves on the
// seconds of the wall clock reading of a time that has both readings: a
// time.Time is {wall uint64; ext int64; loc *Location}, the seconds in
// wall's bits 30 to 62. Then it checks what it made.
func afterSleep(t *testing.T, from time.Time, wall, awake time.Duration) time.Time {
	t.Helper()
	to := from.Add(awake)
	fields := (*struct {
		wall uint64
		ext  int64
		loc  *time.Location
	})(unsafe.Pointer(&to))
	fields.wall += uint64((wall-awake)/time.Second) << 30
	if byWall, byProgram := to.Round(0).Sub(from.Round(0)), to.Sub(from); byWall != wall || byProgram != awake {
		t.Fatalf("made a time %v later by the wall clock and %v by the program's, want %v and %v", byWall, byProgram, wall, awake)
	}
	return to
}

// A wait for the ticker that the wall clock says lasted much longer than
// its minute means the computer slept, whichever clock the ticker counted
// by: the program's clock counts the sleep on Windows and leaves it out on
// macOS and Linux. A clock set less than a minute forward is no sleep.
func TestASleepIsAWaitMuchLongerThanTheTickersMinute(t *testing.T) {
	from := time.Now()
	for _, c := range []struct {
		name  string
		to    time.Time
		slept time.Duration
	}{
		{"awake", from.Add(vitalsEvery), 0},
		{"clock set 50 s forward", afterSleep(t, from, vitalsEvery+50*time.Second, vitalsEvery), 0},
		{"Windows, 3 h asleep", from.Add(3 * time.Hour), 3*time.Hour - vitalsEvery},
		{"macOS and Linux, 3 h asleep", afterSleep(t, from, 3*time.Hour+vitalsEvery, vitalsEvery), 3 * time.Hour},
	} {
		var s lastSleep
		s.waited(from, c.to)
		if s.slept != c.slept || s.woke.IsZero() != (c.slept == 0) {
			t.Errorf("%s: slept %v, woke %v; want %v", c.name, s.slept, s.woke, c.slept)
		}
	}
}

// The vitals file says when the first write after a sleep ran and how long
// the computer slept, next to the program's counts and where it runs from;
// nothing of a sleep while the computer stayed awake. The program's clock
// counts the sleep on Windows, not on macOS and Linux.
func TestVitalsSayWhenTheComputerWoke(t *testing.T) {
	t0 := time.Now()
	awake := func(prev time.Time) time.Time { return prev.Add(vitalsEvery) }
	for _, c := range []struct {
		name  string
		sleep func(prev time.Time) time.Time
		slept string
	}{
		{"awake", awake, ""},
		{"Windows", func(prev time.Time) time.Time { return prev.Add(3 * time.Hour) }, "10740"},
		{"macOS and Linux", func(prev time.Time) time.Time {
			return afterSleep(t, prev, 3*time.Hour+vitalsEvery, vitalsEvery)
		}, "10800"},
	} {
		// The clock moves only while the goroutine waits for its ticker:
		// a minute awake, then the case's wait, then a minute awake.
		clock := t0
		steps := []func(time.Time) time.Time{awake, c.sleep, awake}
		var woke time.Time
		wait := func() bool {
			if len(steps) == 0 {
				return false
			}
			clock = steps[0](clock)
			if len(steps) == 2 {
				woke = clock
			}
			steps = steps[1:]
			return true
		}
		path := filepath.Join(t.TempDir(), "spytify-ui.crash.log")
		extra := func() map[string]string { return map[string]string{"ui.rows": "3"} }
		where := func() map[string]string { return map[string]string{"exe.drive": "fixed"} }
		keepVitals(VitalsOf(path), t0, extra, where, wait, func() time.Time { return clock })

		got := ReadVitals(path)
		if got["ui.rows"] != "3" || got["exe.drive"] != "fixed" || got["go.goroutines"] == "" {
			t.Errorf("%s: vitals %v", c.name, got)
		}
		if c.slept == "" {
			if got["woke_at"] != "" || got["slept_s"] != "" {
				t.Errorf("%s: awake all along, vitals %v", c.name, got)
			}
			continue
		}
		if want := strconv.FormatInt(woke.Unix(), 10); got["woke_at"] != want || got["slept_s"] != c.slept {
			t.Errorf("%s: woke_at %q slept_s %q, want %s and %s", c.name, got["woke_at"], got["slept_s"], want, c.slept)
		}
	}
}
