//go:build darwin

package capture

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRouteHelper writes a shell script that stands for spytify-tap.
func fakeRouteHelper(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "spytify-tap")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// The Router asks the helper with its arguments alone, no --pid: the
// default output is no process's. A device's UID may hold spaces.
func TestTheRouteIsAskedOfTheHelper(t *testing.T) {
	h := fakeRouteHelper(t, `echo "$@" > "$0.args"; echo "cable VB-Cable UID"; echo "plays Built-in Output"`)
	cable, plays, err := NewRouter().read(Route{Helper: h}, 7)
	if err != nil {
		t.Fatal(err)
	}
	if cable != "VB-Cable UID" || plays != "Built-in Output" {
		t.Errorf("read cable %q, plays %q", cable, plays)
	}
	if args, _ := os.ReadFile(h + ".args"); strings.TrimSpace(string(args)) != "--get-route" {
		t.Errorf("the helper was run with %q", args)
	}
}

// A run of the helper that fails says why; one that never answers is ended:
// a session waits for the route before it records.
func TestARouteHelperThatFailsOrHangsIsReported(t *testing.T) {
	h := fakeRouteHelper(t, `echo "spytify-tap: no such output" >&2; exit 1`)
	if _, err := routeCmd(h, 1, "--set-route", "gone"); err == nil || !strings.Contains(err.Error(), "no such output") {
		t.Errorf("a helper that failed: %v", err)
	}
	defer func(d time.Duration) { helperTimeout = d }(helperTimeout)
	helperTimeout = 300 * time.Millisecond
	h = fakeRouteHelper(t, `exec sleep 30`)
	start := time.Now()
	_, err := routeCmd(h, 1, "--get-route")
	if err == nil || !strings.Contains(err.Error(), "gave no answer") {
		t.Errorf("a helper that gave no answer: %v", err)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("ended after %v", d)
	}
}
