package core

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/pkg/proto"
)

// near checks that facts[key] is a number of seconds within one of want.
func near(t *testing.T, facts map[string]string, key string, want int64) {
	t.Helper()
	got, err := strconv.ParseInt(facts[key], 10, 64)
	if err != nil || got < want-1 || got > want+1 {
		t.Errorf("%s = %q, want about %d", key, facts[key], want)
	}
}

// A temp file that cannot be written to says what may have broken it:
// the error number, how long the player's last pause lasted and how long
// ago it ended, how long the file had been open, and how long ago the
// computer woke. The four events of #971 on a network or "not ready"
// drive came after a pause of 7 to 15 hours, their take's file open
// since before it.
func TestAWriteErrorSaysThePauseTheFileAndTheWake(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	now := time.Now()
	r.s.deps.sinceWake = func() (time.Duration, bool) { return 3 * time.Second, true }
	seg := &segment{opened: now.Add(-13 * time.Hour)}
	err := &os.PathError{Op: "write", Path: filepath.Join(r.out, ".spytify", "t-001.wav"), Err: syscall.Errno(21)}

	r.s.pause, r.s.resumedAt = 13*time.Hour, now.Add(-2*time.Second)
	f := r.s.writeFacts(seg, err)
	if f["output.errno"] != "21" || f["output.op"] != "write" || f["output.default"] != "no" {
		t.Errorf("facts %v", f)
	}
	near(t, f, "write.pause_s", 13*3600)
	near(t, f, "write.since_pause_s", 2)
	near(t, f, "write.file_age_s", 13*3600)
	near(t, f, "write.since_wake_s", 3)

	// Still paused, for an hour.
	r.s.pausedAt = now.Add(-time.Hour)
	f = r.s.writeFacts(seg, err)
	near(t, f, "write.pause_s", 3600)
	if f["write.since_pause_s"] != "paused" {
		t.Errorf("write.since_pause_s = %q while paused", f["write.since_pause_s"])
	}

	// No pause, no file open, no wake seen.
	r = bareRig(t, nil, endOnStop)
	f = r.s.writeFacts(&segment{}, err)
	for _, k := range []string{"write.pause_s", "write.since_pause_s", "write.file_age_s", "write.since_wake_s"} {
		if f[k] != "none" {
			t.Errorf("%s = %q, want none", k, f[k])
		}
	}
}

// A temp file that cannot be made, after the player paused and played
// again, is reported with its facts: the error number, where the output
// folder is, and the pause; no file was open yet.
func TestATempFileThatCannotBeMadeSaysWhatMayHaveBrokenIt(t *testing.T) {
	r := newRig(t, nil, endOnStop)
	if err := os.MkdirAll(filepath.Join(r.out, ".spytify", "t-002.wav"), 0o755); err != nil {
		t.Fatal(err)
	}
	playA(r)
	r.status(meta.Paused)
	r.quiet(500)
	r.status(meta.Playing)
	thenB(r)
	r.result("facts")
	r.mu.Lock()
	errs := r.errs
	r.mu.Unlock()
	if len(errs) != 1 || errs[0].Code != proto.ErrorTempFile {
		t.Fatalf("errors %+v, want one temp_file", errs)
	}
	f := errs[0].Facts
	if f["output.errno"] == "" || f["output.op"] != "open" || f["output.exists"] != "yes" || f["output.known"] == "" {
		t.Errorf("facts %v", f)
	}
	if (runtime.GOOS == "windows" || runtime.GOOS == "linux" || runtime.GOOS == "darwin") && f["output.drive"] == "" {
		t.Errorf("no output.drive in %v", f)
	}
	near(t, f, "write.pause_s", 0)
	near(t, f, "write.since_pause_s", 0)
	if f["write.file_age_s"] != "none" || f["write.since_wake_s"] != "none" {
		t.Errorf("facts %v", f)
	}
}
