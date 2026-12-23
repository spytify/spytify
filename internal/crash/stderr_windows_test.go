//go:build windows

package crash

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// captureTo has the child of the tests below keep its crash log there,
// capture its stderr, log a line and stop on a fatal error; captureUnreadTo
// the same with CaptureUnreadStderr.
const (
	captureTo       = "CRASH_TEST_CAPTURE_TO"
	captureUnreadTo = "CRASH_TEST_CAPTURE_UNREAD_TO"
)

func init() {
	capture := CaptureStderr
	path := os.Getenv(captureTo)
	if p := os.Getenv(captureUnreadTo); p != "" {
		capture, path = CaptureUnreadStderr, p
	}
	if path != "" {
		Keep(path)
		capture(path)
		os.Stderr.WriteString("a log line\n")
		var mu sync.Mutex
		mu.Unlock()
	}
}

// Started with no stderr, as Explorer starts Spytify.exe (here, the null
// device), the program keeps the fatal error's message for the next run.
func TestCaptureStderrKeepsTheFatalError(t *testing.T) {
	path := filepath.Join(crashDir(t), "spytify-ui.crash.log")
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), captureTo+"="+path)
	if err := cmd.Run(); err == nil {
		t.Fatal("the child did not stop")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trace := WithLost(path, string(b))
	if got := Headline(trace); got != "fatal error: sync: unlock of unlocked mutex" {
		t.Errorf("headline %q from:\n%s", got, trace)
	}
}

// Given a stderr, the program keeps it, and no file is written.
func TestCaptureStderrLeavesAGivenStderr(t *testing.T) {
	path := filepath.Join(crashDir(t), "spytify-ui.crash.log")
	var stderr bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), captureTo+"="+path)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("the child did not stop")
	}
	if !strings.Contains(stderr.String(), "fatal error: sync: unlock of unlocked mutex") {
		t.Errorf("stderr holds %q", stderr.String())
	}
	if _, err := os.Stat(StderrOf(path)); err == nil {
		t.Error("a stderr file was written")
	}
}

// Given a pipe, as the app gives spytifyd, CaptureUnreadStderr keeps the
// fatal error's message for the next run, and the log still goes to the
// pipe.
func TestCaptureUnreadStderrTakesAPipe(t *testing.T) {
	path := filepath.Join(crashDir(t), "spytifyd.crash.log")
	var stderr bytes.Buffer
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), captureUnreadTo+"="+path)
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatal("the child did not stop")
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trace := WithLost(path, string(b))
	if got := Headline(trace); got != "fatal error: sync: unlock of unlocked mutex" {
		t.Errorf("headline %q from:\n%s", got, trace)
	}
	if got := stderr.String(); got != "a log line\n" {
		t.Errorf("the pipe got %q", got)
	}
}

// Given a file, CaptureUnreadStderr leaves it, as CaptureStderr does.
func TestCaptureUnreadStderrLeavesAFile(t *testing.T) {
	dir := crashDir(t)
	path := filepath.Join(dir, "spytifyd.crash.log")
	given, err := os.Create(filepath.Join(dir, "given.txt"))
	if err != nil {
		t.Fatal(err)
	}
	defer given.Close()
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	cmd.Env = append(os.Environ(), captureUnreadTo+"="+path)
	cmd.Stderr = given
	if err := cmd.Run(); err == nil {
		t.Fatal("the child did not stop")
	}
	if b, _ := os.ReadFile(given.Name()); !strings.Contains(string(b), "a log line\nfatal error: sync: unlock of unlocked mutex") {
		t.Errorf("the file holds %q", b)
	}
	if _, err := os.Stat(StderrOf(path)); err == nil {
		t.Error("a stderr file was written")
	}
}
