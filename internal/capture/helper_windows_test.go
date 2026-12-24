package capture

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
)

// TestMain lets the test binary stand in for spytify-tap.exe, as the sh
// scripts of helper_darwin_test.go do on macOS: started with
// SPYTIFY_FAKE_TAP, it writes what the helper would and exits.
func TestMain(m *testing.M) {
	if mode := os.Getenv("SPYTIFY_FAKE_TAP"); mode != "" {
		os.Exit(fakeTap(mode))
	}
	os.Exit(m.Run())
}

// fakeTap is spytify-tap.exe in mode:
//   - fail-until: exits 1 with no header until the file
//     SPYTIFY_FAKE_TAP_WORKS exists, then gives its header and 10 ms of
//     silence and exits 1;
//   - stream: its header, then 10 ms of silence every 10 ms;
//   - volume: says two volumes, then streams;
//   - burst: its header and 10 s of silence at once, then nothing.
func fakeTap(mode string) int {
	const header = "SPYTIFY-TAP f32le 48000 2\n"
	chunk := make([]byte, 3840) // 10 ms at 48 kHz, stereo float
	switch mode {
	case "fail-until":
		if _, err := os.Stat(os.Getenv("SPYTIFY_FAKE_TAP_WORKS")); err != nil {
			os.Stderr.WriteString("spytify-tap: not permitted\n")
			return 1
		}
		os.Stdout.WriteString(header)
		os.Stdout.Write(chunk)
		return 1
	case "volume":
		os.Stderr.WriteString("spytify-tap: recording 1 at 48000 Hz, the mix rate of My Speakers\n")
		os.Stderr.WriteString("spytify-tap: volume 0.850\n")
		os.Stderr.WriteString("spytify-tap: volume 0.400\n")
		fallthrough
	case "stream":
		os.Stdout.WriteString(header)
		for {
			if _, err := os.Stdout.Write(chunk); err != nil {
				return 0
			}
			time.Sleep(10 * time.Millisecond)
		}
	case "burst":
		os.Stdout.WriteString(header)
		if _, err := os.Stdout.Write(make([]byte, 1000*len(chunk))); err != nil {
			return 1
		}
		time.Sleep(time.Minute)
		return 0
	}
	return 2
}

// standInArgs runs no test in the stand-in, should SPYTIFY_FAKE_TAP be
// missing.
func standInArgs(target.Target) ([]string, bool) { return []string{"-test.run=^$"}, true }

// copyTestBinary puts the test binary at path, as spytify-tap.exe.
func copyTestBinary(t *testing.T, path string) {
	t.Helper()
	in, err := os.Open(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
}

// logLines keeps the lines a Helper logs.
type logLines struct {
	mu    sync.Mutex
	lines []string
}

func (l *logLines) logf(format string, args ...any) {
	l.mu.Lock()
	l.lines = append(l.lines, fmt.Sprintf(format, args...))
	l.mu.Unlock()
}

// after gives the rest of each line logged that starts with prefix.
func (l *logLines) after(prefix string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var rest []string
	for _, line := range l.lines {
		if r, ok := strings.CutPrefix(line, prefix); ok {
			rest = append(rest, r)
		}
	}
	return rest
}

// A helper that keeps exiting without its header is started again less
// and less often; once it gives its header, the wait starts over (#867).
// The waits are read from the log: starting a process on Windows takes
// too long to count the runs in a second, as the macOS test does.
func TestAFailingHelperIsRetriedLessOften(t *testing.T) {
	works := filepath.Join(t.TempDir(), "works")
	t.Setenv("SPYTIFY_FAKE_TAP", "fail-until")
	t.Setenv("SPYTIFY_FAKE_TAP_WORKS", works)
	var log logLines
	h := newHelper(os.Args[0], standInArgs, log.logf)
	h.retryFirst, h.retryLast = 20*time.Millisecond, 160*time.Millisecond
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	go func() {
		for range h.Frames() {
		}
	}()
	const said = "capture: the helper keeps ending with no audio; trying again in "
	// 20 ms after the first run, then 40, 80 and 160, each said once; a
	// fixed wait says none.
	waits := func(want ...string) {
		t.Helper()
		deadline := time.Now().Add(20 * time.Second)
		for {
			got := log.after(said)
			if strings.Join(got, " ") == strings.Join(want, " ") {
				return
			}
			if len(got) > len(want) || time.Now().After(deadline) {
				t.Fatalf("waits said %v, want %v", got, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waits("40ms", "80ms", "160ms")
	if err := os.WriteFile(works, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for h.Health()["capture.header"] != "yes" {
		if time.Now().After(deadline) {
			t.Fatalf("no run gave its header: health %v", h.Health())
		}
		time.Sleep(time.Millisecond)
	}
	// A run gave its header: failing again, the helper waits 20 ms, then
	// 40 ms, said again, not 160 ms.
	if err := os.Remove(works); err != nil {
		t.Fatal(err)
	}
	waits("40ms", "80ms", "160ms", "40ms")
}

// A helper that cannot start says why, without its path, and counts the
// run as exit 1; once a run starts, the reason goes away (#954).
func TestAHelperThatCannotStartSaysWhy(t *testing.T) {
	dir := t.TempDir()
	helper := filepath.Join(dir, "spytify-tap.exe")
	t.Setenv("SPYTIFY_FAKE_TAP", "stream")
	h := newHelper(helper, standInArgs, t.Logf)
	h.retryFirst, h.retryLast = 20*time.Millisecond, 20*time.Millisecond
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	go func() {
		for range h.Frames() {
		}
	}()
	// One look at the health: the next run clears the reason as it begins.
	deadline := time.Now().Add(5 * time.Second)
	var e string
	for {
		hl := h.Health()
		if e = hl["capture.start_error"]; e != "" && strings.HasPrefix(hl["capture.last_exits"], "1") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no failed start counted: health %v", hl)
		}
		time.Sleep(time.Millisecond)
	}
	// "The system cannot find the file specified.", in Windows' language.
	if want := "fork/exec: " + syscall.ERROR_FILE_NOT_FOUND.Error(); e != want {
		t.Fatalf("capture.start_error = %q, want %q", e, want)
	}
	copyTestBinary(t, helper)
	deadline = time.Now().Add(10 * time.Second)
	for {
		hl := h.Health()
		if _, ok := hl["capture.start_error"]; !ok && hl["capture.header"] == "yes" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("a run started, but health is %v", hl)
		}
		time.Sleep(time.Millisecond)
	}
}

// The volume the running helper says it read comes out of Volumes, the
// latest one first, and stays out of the lines kept for its health
// (#907): the mixer watch reads it there, and starts no helper to ask.
func TestTheHelpersVolumeComesOutOfVolumes(t *testing.T) {
	t.Setenv("SPYTIFY_FAKE_TAP", "volume")
	h := newHelper(os.Args[0], standInArgs, t.Logf)
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-h.Frames():
		case v := <-h.Volumes():
			if v != 0.4 {
				// 0.85 may be taken before 0.4 comes.
				if v == 0.85 {
					continue
				}
				t.Fatalf("volume %v, want 0.4", v)
			}
			if e := h.Health()["capture.stderr"]; e != "recording 1 at 48000 Hz, the mix rate of a device" {
				t.Fatalf("lines kept %q, want the recording line only", e)
			}
			return
		case <-deadline:
			t.Fatalf("no volume from the helper; health %v", h.Health())
		}
	}
}

// A session that stops reading for a while, as one writing to a disk that
// stalls does, loses nothing of what the helper sends meanwhile: the
// queue holds 10 s of audio sent at once (#873; 2.56 s before).
func TestAStalledSessionLosesNoAudioForAWhile(t *testing.T) {
	t.Setenv("SPYTIFY_FAKE_TAP", "burst")
	var log logLines
	h := newHelper(os.Args[0], standInArgs, log.logf)
	// The stand-in sends nothing after its burst: it is not restarted
	// while the test looks.
	h.frameTimeout = time.Minute
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	// Nothing reads Frames: the session is stalled.
	deadline := time.Now().Add(20 * time.Second)
	for len(h.Frames()) < 1000 && h.Overruns() == 0 {
		if time.Now().After(deadline) {
			t.Fatalf("%d chunks queued in 20 s; log %q", len(h.Frames()), log.after(""))
		}
		time.Sleep(time.Millisecond)
	}
	if n := h.Overruns(); n != 0 {
		t.Fatalf("%d chunks of 1000 dropped while the session did not read (%d queued)", n, len(h.Frames()))
	}
	for i := range 1000 {
		select {
		case c := <-h.Frames():
			if len(c.Data) != 3840 {
				t.Fatalf("chunk %d has %d bytes, want 3840", i, len(c.Data))
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%d chunks of 1000", i)
		}
	}
}
