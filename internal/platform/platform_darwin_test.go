//go:build darwin

package platform

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
)

// fakeTap writes a shell script that stands for spytify-tap: it keeps the
// system's default output in dir/plays, answers --get-route and
// --set-route, and otherwise writes its arguments to dir/runs and streams
// silence. cable is VB-Cable's UID, "-" for none.
func fakeTap(t *testing.T, cable string) (helper, dir string) {
	t.Helper()
	dir = t.TempDir()
	setOutput(t, dir, "Speakers")
	script := fmt.Sprintf(`#!/bin/sh
dir='%s'
case "$1" in
--get-route) echo "cable %s"; echo "plays $(cat "$dir/plays")"; exit 0;;
--set-route) printf %%s "$2" > "$dir/plays"; exit 0;;
esac
echo "$@" >> "$dir/runs"
printf 'SPYTIFY-TAP f32le 48000 2\n'
exec cat /dev/zero
`, dir, cable)
	helper = filepath.Join(dir, "spytify-tap")
	if err := os.WriteFile(helper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return helper, dir
}

func setOutput(t *testing.T, dir, uid string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, "plays"), []byte(uid), 0o644); err != nil {
		t.Fatal(err)
	}
}

func output(dir string) string {
	b, _ := os.ReadFile(filepath.Join(dir, "plays"))
	return string(b)
}

func gone(path string) bool {
	_, err := os.Stat(path)
	return errors.Is(err, fs.ErrNotExist)
}

type lines struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lines) logf(format string, args ...any) {
	l.mu.Lock()
	defer l.mu.Unlock()
	fmt.Fprintf(&l.b, format+"\n", args...)
}

func (l *lines) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// record opens b's capture for the player and waits for its first frames.
func record(t *testing.T, b Backends) func() error {
	t.Helper()
	player := target.Target{BundleID: "org.example.player"}
	c, _, err := b.New(player)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Open(context.Background(), player); err != nil {
		t.Fatal(err)
	}
	select {
	case <-c.Frames():
	case <-time.After(10 * time.Second):
		t.Fatal("no frames after 10 s")
	}
	return c.Close
}

// During a session the system's default output is the virtual cable, the
// helper is told of it and of the output to give back, and the user has
// that output back when the session ends.
func TestTheSystemsOutputGoesToTheCableForASession(t *testing.T) {
	helper, dir := fakeTap(t, "VB-Cable")
	state := t.TempDir()
	var log lines
	b := Backends{TapHelper: helper, StateDir: state, ProtectOutput: func() bool { return true }, Logf: log.logf}
	closeCapture := record(t, b)
	if got := output(dir); got != "VB-Cable" {
		t.Errorf("during the session the default output is %q", got)
	}
	if gone(filepath.Join(state, "route.json")) {
		t.Error("the user's output is not saved")
	}
	if runs, _ := os.ReadFile(filepath.Join(dir, "runs")); !strings.Contains(string(runs), "--bundle-id org.example.player --cable VB-Cable --back Speakers") {
		t.Errorf("the helper ran with %q", runs)
	}
	closeCapture()
	if got := output(dir); got != "Speakers" {
		t.Errorf("after the session the default output is %q", got)
	}
	if !gone(filepath.Join(state, "route.json")) {
		t.Error("the saved output is left after the session")
	}
	t.Log(log.String())
}

// The user who chose another output during the session keeps it.
func TestAnOutputChosenDuringTheSessionStays(t *testing.T) {
	helper, dir := fakeTap(t, "VB-Cable")
	state := t.TempDir()
	b := Backends{TapHelper: helper, StateDir: state, ProtectOutput: func() bool { return true }, Logf: t.Logf}
	closeCapture := record(t, b)
	setOutput(t, dir, "Headphones")
	closeCapture()
	if got := output(dir); got != "Headphones" {
		t.Errorf("after the session the default output is %q", got)
	}
	if !gone(filepath.Join(state, "route.json")) {
		t.Error("the saved output is left after the session")
	}
}

// When spytifyd and the helper both died during a session, the next launch
// gives the user's output back, though the player does not run.
func TestTheNextLaunchGivesTheSystemsOutputBack(t *testing.T) {
	helper, dir := fakeTap(t, "VB-Cable")
	setOutput(t, dir, "VB-Cable")
	state := t.TempDir()
	if err := os.WriteFile(filepath.Join(state, "route.json"), []byte(`{"output":"Speakers"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	Backends{TapHelper: helper, StateDir: state, Logf: t.Logf}.RecoverAtLaunch()
	if got := output(dir); got != "Speakers" {
		t.Errorf("after the launch the default output is %q", got)
	}
	if !gone(filepath.Join(state, "route.json")) {
		t.Error("the saved output is left")
	}
}

// Without VB-Cable the session records as it did, and the log says why.
func TestWithoutACableTheSessionRecordsAsBefore(t *testing.T) {
	helper, dir := fakeTap(t, "-")
	state := t.TempDir()
	var log lines
	b := Backends{TapHelper: helper, StateDir: state, ProtectOutput: func() bool { return true }, Logf: log.logf}
	closeCapture := record(t, b)
	defer closeCapture()
	if runs, _ := os.ReadFile(filepath.Join(dir, "runs")); strings.TrimSpace(string(runs)) != "--bundle-id org.example.player" {
		t.Errorf("the helper ran with %q", runs)
	}
	if got := output(dir); got != "Speakers" {
		t.Errorf("the default output is %q", got)
	}
	if !gone(filepath.Join(state, "route.json")) {
		t.Error("an output was saved with no cable")
	}
	if !strings.Contains(log.String(), "none is installed") {
		t.Errorf("the log does not say there is no cable:\n%s", log.String())
	}
}
