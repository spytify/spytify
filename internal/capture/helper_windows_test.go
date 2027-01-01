package capture

import (
	"context"
	"fmt"
	"io"
	"maps"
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
//   - burst: its header and 10 s of silence at once, then nothing;
//   - says: its first run fails, its second sees the player end, its
//     third says the rate it records at and streams;
//   - outputs: its first run records from the default output, the player
//     having no audio session yet, until the player plays to its own
//     output; its second records from that one and streams;
//   - last-lines: writes its first line on stderr, waits for the file
//     SPYTIFY_FAKE_TAP_BUSY.<run> that says spytifyd is logging it, then
//     writes the rest of its lastLines lines and exits 1;
//   - hang: answers nothing for 30 s.
//
// says, outputs and last-lines count their runs in the file
// SPYTIFY_FAKE_TAP_RUNS.
func fakeTap(mode string) int {
	const header = "SPYTIFY-TAP f32le 48000 2\n"
	chunk := make([]byte, 3840) // 10 ms at 48 kHz, stereo float
	run := func() int {
		path := os.Getenv("SPYTIFY_FAKE_TAP_RUNS")
		f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			return 0
		}
		f.WriteString("run\n")
		f.Close()
		b, _ := os.ReadFile(path)
		return strings.Count(string(b), "run")
	}
	switch mode {
	case "says":
		switch run() {
		case 1:
			os.Stderr.WriteString("spytify-tap: first try\n")
			return 1
		case 2:
			os.Stderr.WriteString("spytify-tap: process 1 ended\n")
			return 3
		}
		os.Stderr.WriteString("spytify-tap: recording 1 at 48000 Hz, the mix rate of My Speakers\n")
		mode = "stream"
	case "outputs":
		if run() == 1 {
			os.Stderr.WriteString("spytify-tap: recording 1 at 48000 Hz, the mix rate of Desk Speakers, the default output\n")
			os.Stdout.WriteString(header)
			os.Stdout.Write(chunk)
			os.Stderr.WriteString("spytify-tap: the output device of process 1 changed\n")
			return helperExitChanged
		}
		os.Stderr.WriteString("spytify-tap: recording 1 at 16000 Hz, the mix rate of Headset (Hands-Free)\n")
		mode = "stream"
	case "last-lines":
		n := run()
		fmt.Fprintf(os.Stderr, "spytify-tap: run %d line 1\n", n)
		busy := fmt.Sprintf("%s.%d", os.Getenv("SPYTIFY_FAKE_TAP_BUSY"), n)
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			if _, err := os.Stat(busy); err == nil {
				break
			}
		}
		for i := 2; i <= lastLines; i++ {
			fmt.Fprintf(os.Stderr, "spytify-tap: run %d line %d\n", n, i)
		}
		return 1
	}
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
	case "hang":
		time.Sleep(30 * time.Second)
		return 0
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

// The output device the helper says it records from comes out of Outputs:
// the default output while the player has no audio session yet, then,
// once the player plays to its own output and the helper starts again,
// that one, which wins. Its name stays out of the lines kept for the
// health, as before.
func TestTheHelpersOutputComesOutOfOutputs(t *testing.T) {
	t.Setenv("SPYTIFY_FAKE_TAP", "outputs")
	t.Setenv("SPYTIFY_FAKE_TAP_RUNS", filepath.Join(t.TempDir(), "runs"))
	h := newHelper(os.Args[0], standInArgs, t.Logf)
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	byDefault := Output{Name: "Desk Speakers", Rate: 48000, Default: true}
	own := Output{Name: "Headset (Hands-Free)", Rate: 16000}
	kept := "recording 1 at 48000 Hz, the mix rate of a device, the default output\nthe output device of process 1 changed\nrecording 1 at 16000 Hz, the mix rate of a device"
	var got []Output
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-h.Frames():
			if len(got) > 0 && got[len(got)-1] == own && h.Health()["capture.stderr"] == kept {
				return
			}
		case o := <-h.Outputs():
			if o != byDefault && o != own {
				t.Fatalf("output %+v, want %+v then %+v", o, byDefault, own)
			}
			got = append(got, o)
		case <-deadline:
			t.Fatalf("outputs %+v, want %+v last; lines kept %q, want %q", got, own, h.Health()["capture.stderr"], kept)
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

// The helper's health counts its runs after the first, keeps its exit
// statuses and its last stderr lines without the device's name, says it
// got its header, and names the Windows capture (#763).
func TestTheHelperSaysWhatItDid(t *testing.T) {
	t.Setenv("SPYTIFY_FAKE_TAP", "says")
	t.Setenv("SPYTIFY_FAKE_TAP_RUNS", filepath.Join(t.TempDir(), "runs"))
	h := newHelper(os.Args[0], standInArgs, t.Logf)
	h.retryFirst = 20 * time.Millisecond
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	want := map[string]string{
		"capture.backend":            "wasapi",
		"capture.restarts":           "2",
		"capture.last_exits":         "1,3",
		"capture.header":             "yes",
		"capture.waiting_for_player": "no",
		"capture.stderr":             "first try\nprocess 1 ended\nrecording 1 at 48000 Hz, the mix rate of a device",
	}
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-h.Frames():
			if maps.Equal(h.Health(), want) {
				return
			}
		case <-deadline:
			t.Fatalf("health %v, want %v", h.Health(), want)
		}
	}
}

// A helper waiting for the player says so, and that it never ran (#763).
func TestAWaitingHelperSaysSo(t *testing.T) {
	h := newHelper(os.Args[0], func(target.Target) ([]string, bool) { return nil, false }, t.Logf)
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	want := map[string]string{"capture.backend": "wasapi", "capture.restarts": "0", "capture.last_exits": "", "capture.header": "no", "capture.waiting_for_player": "yes"}
	deadline := time.Now().Add(5 * time.Second)
	for !maps.Equal(h.Health(), want) {
		if time.Now().After(deadline) {
			t.Fatalf("health %v, want %v", h.Health(), want)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// lastLines is how many lines the last-lines stand-in writes: all but its
// first wait in the pipe, whose buffer holds 4 KiB.
const lastLines = 50

// The lines a helper writes as it exits, such as spytify-tap's
// "... failed (0x...)", are read before its exit is counted: Wait closes
// the pipe they wait in (#805). The log stalls for 500 ms on the helper's
// first line, as on a busy disk, and the helper writes the others and
// exits meanwhile: they are still in the pipe as it exits. The helper's
// wait for its pipes, 2 s, outlasts one stall on a busy computer. It did
// not outlast 300 lines that each slept 2 ms on CI's runner while another
// test built spytifyd: there, each sleep lasted several times longer.
func TestTheHelpersLastLinesAreKept(t *testing.T) {
	dir := t.TempDir()
	busy := filepath.Join(dir, "busy")
	t.Setenv("SPYTIFY_FAKE_TAP", "last-lines")
	t.Setenv("SPYTIFY_FAKE_TAP_RUNS", filepath.Join(dir, "runs"))
	t.Setenv("SPYTIFY_FAKE_TAP_BUSY", busy)
	logf := func(format string, args ...any) {
		rest, ok := strings.CutSuffix(fmt.Sprintf(format, args...), " line 1")
		run, ok2 := strings.CutPrefix(rest, "capture: run ")
		if !ok || !ok2 {
			return
		}
		// Not written, the helper waits 10 s, and its exit is late.
		_ = os.WriteFile(busy+"."+run, nil, 0o644)
		time.Sleep(500 * time.Millisecond)
	}
	h := newHelper(os.Args[0], standInArgs, logf)
	if _, err := h.Open(context.Background(), target.Target{}); err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	for run := 1; run <= 3; run++ {
		exits := strings.TrimSuffix(strings.Repeat("1,", run), ",")
		deadline := time.Now().Add(10 * time.Second)
		for h.Health()["capture.last_exits"] != exits {
			if time.Now().After(deadline) {
				t.Fatalf("run %d: health %v", run, h.Health())
			}
			time.Sleep(time.Millisecond)
		}
		lines := strings.Split(h.Health()["capture.stderr"], "\n")
		if last, want := lines[len(lines)-1], fmt.Sprintf("run %d line %d", run, lastLines); last != want {
			t.Fatalf("run %d ended: its last line kept is %q, want %q", run, last, want)
		}
	}
}

// A run of the helper that never answers is ended: a session waits for the
// player's route before it records, and its end for the output given back.
func TestAHelperThatGivesNoAnswerIsEnded(t *testing.T) {
	t.Setenv("SPYTIFY_FAKE_TAP", "hang")
	defer func(d time.Duration) { helperTimeout = d }(helperTimeout)
	helperTimeout = 300 * time.Millisecond
	start := time.Now()
	done := make(chan error, 1)
	go func() {
		_, err := helperCmd(os.Args[0], 1, "--get-route")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "gave no answer") {
			t.Errorf("a helper that gave no answer: %v", err)
		}
		if d := time.Since(start); d > 10*time.Second {
			t.Errorf("ended after %v", d)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("still waiting for the helper after 20 s")
	}
}
