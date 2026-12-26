//go:build darwin

package capture

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/target"
)

const (
	// helperBackend names the capture in its health.
	helperBackend = "coreaudio"
	exeSuffix     = ""
	buildHint     = "build it with scripts/build-macos.sh"
)

// MacOSVersion returns the running macOS version, such as "14.2.1".
func MacOSVersion() string {
	v, err := syscall.Sysctl("kern.osproductversion")
	if err != nil {
		return ""
	}
	return v
}

// TapSupported reports whether this macOS has process taps (14.2+).
func TapSupported(version string) bool {
	var major, minor int
	fmt.Sscanf(version, "%d.%d", &major, &minor)
	return major > 14 || (major == 14 && minor >= 2)
}

// NewDarwin prepares the macOS backend: spytify-tap, a small Swift helper
// that uses a Core Audio process tap (macOS 14.2 and later) and exits when
// the player's processes or the output format change. mute makes the
// player inaudible on the speakers while it is recorded
// (player.mute_output); keepAwake has the helper keep the computer awake
// while it runs (recorder.keep_awake). cable, when given, makes VB-Cable the
// system's default output before each run (Router.Engage), and says how the
// helper plays it and gives the user's output back.
func NewDarwin(helperPath string, mute, keepAwake bool, cable func() Engaged, logf func(format string, args ...any)) (*Helper, error) {
	if v := MacOSVersion(); v != "" && !TapSupported(v) {
		return nil, fmt.Errorf("macOS %s has no process taps; macOS 14.2 or later is needed", v)
	}
	helper, err := FindTapHelper(helperPath)
	if err != nil {
		return nil, err
	}
	// The helper finds the player's processes itself and waits for them.
	args := func(t target.Target) ([]string, bool) {
		a := TapArgs(t, mute, keepAwake)
		if cable != nil {
			a = append(a, cable().Args()...)
		}
		return a, true
	}
	h := newHelper(helper, args, logf)
	h.running = func(t target.Target) bool { _, ok := target.FindProcess(t); return ok }
	return h, nil
}

// TapArgs are the spytify-tap arguments that select the target, mute it
// and keep the computer awake.
func TapArgs(t target.Target, mute, keepAwake bool) []string {
	var args []string
	if t.BundleID != "" {
		args = append(args, "--bundle-id", t.BundleID)
	}
	for _, n := range t.ProcessNames {
		args = append(args, "--name", n)
	}
	if mute {
		args = append(args, "--mute")
	}
	if keepAwake {
		args = append(args, "--keep-awake")
	}
	return args
}

func stopHelper(p *os.Process) error { return p.Signal(syscall.SIGTERM) }

// NewRouter returns a Router that switches the system's default output
// through the capture helper. macOS cannot send one app to an output: the
// player follows the default output to the cable, as every app that follows
// it does, and the pid the Router is given does not matter.
func NewRouter() *Router { return &Router{run: routeCmd} }

// helperTimeout is how long a run of routeCmd may take: it answers at once,
// and a session waits for it before it records.
var helperTimeout = 5 * time.Second

// routeCmd runs the helper once with args and returns what it prints. One
// that takes longer than helperTimeout is ended.
func routeCmd(helper string, _ int, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), helperTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, helper, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("%s %s gave no answer in %v", filepath.Base(helper), args[0], helperTimeout)
	case err != nil:
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
