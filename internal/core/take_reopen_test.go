package core

import (
	"fmt"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
)

// brokenHandleErrors are what a write to a file held open over a drop
// fails with while its folder is back. On Windows: ERROR_NOT_READY, a
// drive dismounted; ERROR_UNEXP_NET_ERR and ERROR_NETNAME_DELETED, a
// share that dropped, as SPYTIFY-11 and SPYTIFY-16 tell; and
// ERROR_INVALID_PARAMETER, as WSL's share gives once its distro stops.
// Elsewhere, EIO.
func brokenHandleErrors() []error {
	if runtime.GOOS == "windows" {
		return []error{syscall.Errno(21), syscall.Errno(59), syscall.Errno(64), syscall.Errno(87)}
	}
	return []error{syscall.EIO}
}

// breakTakes makes the handles of the takes' temp files opened before
// broken is set fail with err once it is, as the system fails the handle
// of a file held open while its share dropped or its drive was
// dismounted. The file itself is left as it was: opened again, it takes
// writes, as a file opened after does.
func breakTakes(t *testing.T, broken *atomic.Bool, err error) {
	t.Helper()
	old := openTake
	openTake = func(path string) (pcm.File, error) {
		f, oerr := old(path)
		if oerr != nil {
			return nil, oerr
		}
		before := !broken.Load()
		return &failingFile{File: f.(*os.File), fail: func() error {
			if before && broken.Load() {
				return err
			}
			return nil
		}}, nil
	}
	t.Cleanup(func() { openTake = old })
}

// jobOf is the lines of the takes of title, one a line, "" for none.
func jobOf(r *rig, title string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var lines []string
	for _, j := range r.jobs {
		if strings.Contains(j, fmt.Sprintf("%q", title)) {
			lines = append(lines, j)
		}
	}
	return strings.Join(lines, "\n")
}

// A take whose file stops taking writes during a pause, its folder still
// there, is kept whole: the file is opened again and what is left of the
// take is written to it. Four reports of 2.0.2 (SPYTIFY-11, SPYTIFY-16)
// are such a write, the first after a pause of 7 to 15 hours, to a file
// opened before it, on a network drive or a drive that was "not ready";
// three of them found the folder there at once, and the tracks after were
// saved to it. The take was lost all the same, and its file, which held
// what was written before the pause, was deleted. The break comes in the
// middle of the take, once its file was written to before the pause, or
// at its end, for a take still held in memory until then. The pause ends
// the take where the sound stopped, and the track goes on in a part of
// its own, in a file of its own (#1087).
func TestATakeWhoseFileBreaksDuringAPauseIsKept(t *testing.T) {
	long := info("/x/a", "A", 30000)
	for _, c := range []struct {
		name          string
		before, after int64 // ms of A's music around the pause
	}{
		{"mid-take", 7000, 7000},
		{"take-end", 2000, 1000},
	} {
		script := func(r *rig, broken *atomic.Bool) {
			r.status(meta.Playing)
			r.track(long, 0)
			r.quiet(500)
			r.sound(1, c.before)
			r.status(meta.Paused)
			// The share drops, or the drive sleeps, while the player waits.
			broken.Store(true)
			r.status(meta.Playing)
			r.sound(1, c.after)
			r.quiet(500)
			r.track(trackB, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
			r.result(c.name)
		}
		// The same session with no break: what the take must hold.
		var never atomic.Bool
		control := newRig(t, nil, endOnStop)
		script(control, &never)
		want := jobOf(control, "A")
		if strings.Count(want, "crc=") != 2 || strings.Count(want, " partial") != 2 {
			t.Fatalf("%s: A is not two parts without a break: %v", c.name, control.jobs)
		}
		for _, broke := range brokenHandleErrors() {
			t.Run(fmt.Sprintf("%s/%v", c.name, broke), func(t *testing.T) {
				var broken atomic.Bool
				breakTakes(t, &broken, broke)
				r := newRig(t, nil, endOnStop)
				script(r, &broken)
				r.mu.Lock()
				errs := r.errs
				r.mu.Unlock()
				if len(errs) != 0 {
					t.Errorf("errors %+v, want none", errs)
				}
				if got := jobOf(r, "A"); got != want {
					t.Errorf("A's take is\n  %s\nwant\n  %s\n%s", got, want, strings.Join(r.lines(), "\n"))
				}
				if jobOf(r, "B") == "" {
					t.Errorf("no take of B: %v", r.jobs)
				}
			})
		}
	}
}
