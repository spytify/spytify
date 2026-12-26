package capture

import (
	"bufio"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// What spytify-tap.exe says of the output it records from comes from
// output.h and source.h, which main.cpp includes where the lines were: the
// output's kind, state and bus, never its name, when the recording starts,
// and its state when it changes, which starts the recording again (#809),
// and the rate it records at, the mix rate of the output the player plays
// to, else the default output's, else 48 kHz (#586). output_test.cpp gives
// them output devices of its own.
func TestWindowsTapOutput(t *testing.T) {
	runTapCases(t, buildTapTest(t, "output_test.cpp"))
}

// spytifyd reads each line the helper writes on stderr while it runs: the
// C runtime of the MinGW-w64 that builds the helper buffers stderr when it
// is a pipe, so spytifyd read none until the helper exited, and none at all
// when it killed the helper at the end of a session (stderr.inc, #806).
// output_test.cpp --pipe buffers its stderr as that runtime does, runs
// stderr.inc, writes a line, and waits for its stdin to end.
func TestWindowsTapSaysEachLineWhileItRuns(t *testing.T) {
	cmd := exec.Command(buildTapTest(t, "output_test.cpp"), "--pipe")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	line := make(chan string, 1)
	go func() {
		l, _ := bufio.NewReader(stderr).ReadString('\n')
		line <- strings.TrimRight(l, "\r\n")
	}()
	select {
	case l := <-line:
		if want := "spytify-tap: recording 4242 at 48000 Hz, the mix rate of a device"; l != want {
			t.Errorf("the line read while it runs is %q, want %q", l, want)
		}
	case <-time.After(5 * time.Second):
		t.Error("no line read in 5 s while it runs")
	}
	stdin.Close()
	if err := cmd.Wait(); err != nil {
		t.Errorf("output_test --pipe: %v", err)
	}
}
