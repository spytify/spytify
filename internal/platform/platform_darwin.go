//go:build darwin

package platform

import (
	"os/exec"
	"sync"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// New returns Core Audio process-tap capture (through spytify-tap) and
// AppleScript metadata.
func (b Backends) New(t target.Target) (capture.Capture, meta.NowPlaying, error) {
	var route capture.Route
	var cable func() capture.Engaged
	if b.ProtectOutput != nil && b.ProtectOutput() {
		if r, ok := b.route(); ok {
			route = r
			var told sync.Once
			cable = func() capture.Engaged {
				e := router.Engage(route, systemOutput)
				if e.Cable != "" {
					told.Do(func() {
						b.logf("on macOS the virtual cable is the system's default output during the session: every app that follows it plays there, and is heard through the capture helper")
					})
				}
				return e
			}
		}
	}
	c, err := capture.NewDarwin(b.TapHelper, b.mute(), b.keepAwake(), cable, b.logf)
	if err != nil {
		return nil, nil, err
	}
	m := meta.NewJXA()
	m.Logf = b.logf
	m.Target(t)
	if cable != nil {
		return routed{Helper: c, back: func() { router.Restore(route, systemOutput) }}, m, nil
	}
	return c, m, nil
}

// systemOutput stands for the player in the Router: macOS sends the system's
// default output to the cable, which is no process's, so it is given back
// whether or not the player still runs.
const systemOutput = 1

// RecoverAtLaunch makes the output a crash left on the virtual cable the
// user's again, as soon as the recorder starts: every app that follows the
// default output is silent until then.
func (b Backends) RecoverAtLaunch() {
	if r, ok := b.route(); ok {
		router.Recover(r, systemOutput)
	}
}

// Recover does it too when the player appears, should the first try have
// failed.
func (b Backends) Recover(target.Target) { b.RecoverAtLaunch() }

// Probe checks what the macOS backends need.
func (b Backends) Probe(target.Target) []proto.Check {
	var checks []proto.Check
	v := capture.MacOSVersion()
	checks = append(checks, proto.Check{ID: proto.CheckMacOS, Name: "macOS 14.2 or later", OK: capture.TapSupported(v), Detail: "macOS " + v, Args: []string{v}})
	if p, err := capture.FindTapHelper(b.TapHelper); err != nil {
		checks = append(checks, proto.Check{ID: proto.CheckTapHelper, Name: "capture helper", OK: false, Detail: err.Error()})
	} else {
		checks = append(checks, proto.Check{ID: proto.CheckTapHelper, Name: "capture helper", OK: true, Detail: p + "; macOS asks once for System Audio Recording permission", Args: []string{p}})
	}
	if _, err := exec.LookPath("/usr/bin/osascript"); err != nil {
		checks = append(checks, proto.Check{ID: proto.CheckAppleScript, Name: "AppleScript", OK: false, Detail: err.Error()})
	} else {
		checks = append(checks, proto.Check{ID: proto.CheckAppleScript, Name: "AppleScript", OK: true, Detail: "macOS asks once to let spytify control the player"})
	}
	return checks
}
