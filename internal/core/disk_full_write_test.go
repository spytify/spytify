package core

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

// failingFile is a take's temp file whose writes fail once fail says so,
// as the system fails a write to a file already open: the disk full, the
// drive not ready, the share gone.
type failingFile struct {
	*os.File
	fail func() error
}

func (f *failingFile) Write(b []byte) (int, error) {
	if err := f.fail(); err != nil {
		return 0, &os.PathError{Op: "write", Path: f.Name(), Err: err}
	}
	return f.File.Write(b)
}

// failTakes makes the writes to the takes' temp files fail with what fail
// returns, from the files' first write.
func failTakes(t *testing.T, fail func() error) {
	t.Helper()
	old := openTake
	openTake = func(path string) (pcm.File, error) {
		f, err := old(path)
		if err != nil {
			return nil, err
		}
		return &failingFile{File: f.(*os.File), fail: fail}, nil
	}
	t.Cleanup(func() { openTake = old })
}

// A write the disk has no room for stops the recording at once, with the
// disk_full error the space checked before each track gives, and pauses
// the player when recorder.pause_on_disk_full asks for it. Before, each
// track's take failed the same way while the recording went on, and a full
// disk was a plain write error (#971). The disk refuses the write in the
// middle of a take, or at its end, which a take of under 1 MiB, held in
// memory until then, only reaches.
func TestAWriteTheDiskHasNoRoomForStopsTheRecording(t *testing.T) {
	for _, full := range noRoomErrors {
		for _, c := range []struct {
			name     string
			lengthMs int64
			pause    bool
		}{
			{"mid-take", 12000, true},
			{"mid-take-no-pause", 12000, false},
			{"take-end", 0, true},
		} {
			t.Run(fmt.Sprintf("%s/%s", c.name, full), func(t *testing.T) {
				failTakes(t, func() error { return full })
				tl := loadTimeline(t, "basic")
				if c.lengthMs > 0 {
					for i := range tl.Items {
						tl.Items[i].LengthMs = c.lengthMs
					}
				}
				s := newScenario(t, tl, map[string]any{"recorder.pause_on_disk_full": c.pause})
				s.run(t, tl)
				saved, skipped := outcome(t, s)
				errs := errorsOf(s)
				if len(errs) != 1 || errs[0].Code != proto.ErrorDiskFull || errs[0].FreeMB == nil || !strings.HasPrefix(errs[0].Msg, "only ") {
					t.Fatalf("errors %+v, want one disk_full with the space left\n%s", errs, s.logs)
				}
				if len(saved) != 0 || skipped["Midnight Ferry"] != proto.SkipIncomplete {
					t.Errorf("saved %v, skipped %v", saved, skipped)
				}
				// The recording stopped at once: the take after the one
				// that failed is at most seen to start, and none after it.
				last := "Paper Lanterns"
				if c.name == "take-end" {
					last = "Golden Hour - 2011 Remaster"
				}
				if idOf(s, last) != "" {
					t.Errorf("%q started: the recording went on\n%s", last, s.logs)
				}
				time.Sleep(100 * time.Millisecond)
				if got := slices.Contains(s.player.Commands(), string(proto.CmdPause)); got != c.pause {
					t.Errorf("the player was sent %v", s.player.Commands())
				}
			})
		}
	}
}

// Other write errors leave the recording going as before: a take whose
// file cannot be opened again is lost and the next one is recorded, the
// output folder still there.
func TestAWriteErrorWithRoomLeftDoesNotStopTheRecording(t *testing.T) {
	var takes atomic.Int32
	oldReopen := reopenTake
	reopenTake = func(path string) (pcm.File, error) {
		return nil, &os.PathError{Op: "open", Path: path, Err: errors.New("the file cannot be opened again")}
	}
	t.Cleanup(func() { reopenTake = oldReopen })
	old := openTake
	openTake = func(path string) (pcm.File, error) {
		f, err := old(path)
		if err != nil {
			return nil, err
		}
		first := takes.Add(1) == 1
		return &failingFile{File: f.(*os.File), fail: func() error {
			if first {
				return errors.New("the first take's file broke")
			}
			return nil
		}}, nil
	}
	t.Cleanup(func() { openTake = old })
	tl := loadTimeline(t, "basic")
	for i := range tl.Items {
		tl.Items[i].LengthMs = 12000
	}
	s := newScenario(t, tl, nil)
	s.run(t, tl)
	saved, _ := outcome(t, s)
	errs := errorsOf(s)
	if len(errs) != 1 || errs[0].Code != proto.ErrorWrite || len(saved) != 2 {
		t.Fatalf("errors %+v, saved %v, want one write error and the two other tracks\n%s", errs, saved, s.logs)
	}
}

// A take the disk refuses, at its end or in its middle, is skipped and the
// session ends at once, as when the space left is too small before a take.
// The disk says what it has left; here it has more, as one whose quota is
// spent, and the recording has none.
func TestPinnedDiskFullOnWrite(t *testing.T) {
	old := diskFree
	diskFree = func(string) (int64, bool) { return 10 << 30, true }
	defer func() { diskFree = old }()
	long := info("/x/a", "A", 9000)
	for name, script := range map[string]func(*rig){
		"write-take-end": func(r *rig) {
			r.describe("the disk refuses A's take when it is closed, at the cut")
			playA(r)
			thenB(r)
		},
		"write-mid-take": func(r *rig) {
			r.describe("the disk refuses A's take once 1 MiB of it is written")
			r.status(meta.Playing)
			r.track(long, 0)
			r.quiet(500)
			r.sound(1, 8000)
			r.quiet(500)
			r.status(meta.Stopped)
		},
	} {
		t.Run(name, func(t *testing.T) {
			failTakes(t, func() error { return noRoomErrors[0] })
			r := newRig(t, map[string]any{"recorder.pause_on_disk_full": true}, endOnStop)
			script(r)
			r.check("diskfull/" + name)
			waitFor(t, func() bool { return slices.Contains(r.sent(), proto.CmdPause) }, "player.control pause")
		})
	}
}
