//go:build windows

package capture

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/target"
)

const (
	// helperBackend names the capture in its health.
	helperBackend = "wasapi"
	exeSuffix     = ".exe"
	buildHint     = "build it with scripts/build-windows.sh"
)

// WindowsBuild returns the running Windows build number, such as 22631.
func WindowsBuild() uint32 {
	return windows.RtlGetVersion().BuildNumber
}

// LoopbackSupported reports whether this Windows has process loopback
// capture: Windows 10 version 2004 (build 19041) and later.
func LoopbackSupported(build uint32) bool { return build >= 19041 }

// NewWindows prepares the Windows backend: spytify-tap.exe records the
// player's process tree with WASAPI process loopback, at the mix rate of the
// device it plays to, and exits with status 3 when that process ends or
// that device changes, so the next run finds the player and the rate again.
// cable, when given, sends the player to a virtual cable before each run
// (Router.Engage), and says how the helper plays it and gives it back.
func NewWindows(helperPath string, find func(target.Target) (target.Process, bool), cable func(pid int) Engaged, logf func(format string, args ...any)) (*Helper, error) {
	helper, err := FindTapHelper(helperPath)
	if err != nil {
		return nil, err
	}
	args := func(t target.Target) ([]string, bool) {
		p, ok := find(t)
		if !ok {
			return nil, false
		}
		a := []string{"--pid", strconv.Itoa(p.PID)}
		if cable != nil {
			a = append(a, cable(p.PID).Args()...)
		}
		return a, true
	}
	return newHelper(helper, args, logf), nil
}

func stopHelper(p *os.Process) error { return p.Kill() }

// SessionVolume reads the volume of the audio sessions of pid's process
// tree: the player's slider in the Volume Mixer, from 0 to 1.
func SessionVolume(helper string, pid int) (float64, error) {
	out, err := helperCmd(helper, pid, "--get-volume")
	if err != nil {
		return 0, err
	}
	return strconv.ParseFloat(strings.TrimSpace(out), 64)
}

// SetSessionVolume sets that volume.
func SetSessionVolume(helper string, pid int, v float64) error {
	_, err := helperCmd(helper, pid, "--set-volume", strconv.FormatFloat(v, 'f', 3, 64))
	return err
}

// NewRouter returns a Router that asks Windows through the capture helper.
func NewRouter() *Router { return &Router{run: helperCmd} }

// helperTimeout is how long a run of helperCmd may take: it answers in a
// tenth of a second, and a session waits for it before it records.
var helperTimeout = 5 * time.Second

// helperCmd runs the helper once for pid and returns what it prints. One
// that takes longer than helperTimeout is ended.
func helperCmd(helper string, pid int, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), helperTimeout)
	defer cancel()
	cmd := proc.CommandContext(ctx, helper, append([]string{"--pid", strconv.Itoa(pid)}, args...)...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	cmd.WaitDelay = time.Second
	out, err := cmd.Output()
	var ee *exec.ExitError
	switch {
	case ctx.Err() != nil:
		return "", fmt.Errorf("%s %s gave no answer in %v", filepath.Base(helper), args[0], helperTimeout)
	case errors.As(err, &ee) && ee.ExitCode() == 4:
		return "", ErrNoSession
	case err != nil:
		return "", fmt.Errorf("%v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return string(out), nil
}
