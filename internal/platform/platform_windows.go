//go:build windows

package platform

import (
	"errors"
	"fmt"
	"path/filepath"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// New returns WASAPI process loopback capture (through spytify-tap.exe) and
// the media session API for what plays.
func (b Backends) New(t target.Target) (capture.Capture, meta.NowPlaying, error) {
	if build := capture.WindowsBuild(); !capture.LoopbackSupported(build) {
		//lint:ignore ST1005 the app's error dialog shows it to the user as written
		return nil, nil, fmt.Errorf("Windows build %d has no process loopback capture; Windows 10 version 2004 or later is needed", build)
	}
	var route capture.Route
	var cable func(pid int) (to, own string)
	if b.ProtectOutput != nil && b.ProtectOutput() {
		if r, ok := b.route(); ok {
			route = r
			cable = func(pid int) (string, string) { return router.Engage(route, pid) }
		}
	}
	c, err := capture.NewWindows(b.TapHelper, target.FindProcess, cable, b.logf)
	if err != nil {
		return nil, nil, err
	}
	m := meta.NewSMTC()
	m.Logf = b.logf
	m.Running = func() bool { _, ok := target.FindProcess(t); return ok }
	m.Target(t)
	if helper, err := capture.FindTapHelper(b.TapHelper); err == nil {
		m.Mixer = mixer{helper: helper, t: t, capture: c}
	}
	if cable != nil {
		return routed{Helper: c, back: func() { router.Restore(route, pidOf(t)) }}, m, nil
	}
	return c, m, nil
}

// router is the one route there is: a session's, or what a crash left.
var router = capture.NewRouter()

// routed is a capture that gives the player its own output back when it
// closes.
type routed struct {
	*capture.Helper
	back func()
}

func (r routed) Close() error {
	err := r.Helper.Close()
	r.back()
	return err
}

func (b Backends) route() (capture.Route, bool) {
	helper, err := capture.FindTapHelper(b.TapHelper)
	return capture.Route{Helper: helper, State: filepath.Join(b.StateDir, "route.json"), Logf: b.logf}, err == nil && b.StateDir != ""
}

// pidOf is the player's, 0 when it does not run.
func pidOf(t target.Target) int {
	p, _ := target.FindProcess(t)
	return p.PID
}

// Recover gives the player its own output back when a crash left it on the
// virtual cable.
func (b Backends) Recover(t target.Target) {
	if r, ok := b.route(); ok {
		router.Recover(r, pidOf(t))
	}
}

// mixer reaches the player's audio sessions through spytify-tap.exe: the
// capture's run reports the volume as it changes, and a run of its own
// reads or sets it once.
type mixer struct {
	helper  string
	t       target.Target
	capture *capture.Helper
}

func (x mixer) Volumes() <-chan float64 { return x.capture.Volumes() }

func (x mixer) pid() (int, error) {
	p, ok := target.FindProcess(x.t)
	if !ok {
		return 0, meta.ErrNoPlayer
	}
	return p.PID, nil
}

func (x mixer) Volume() (float64, error) {
	pid, err := x.pid()
	if err != nil {
		return 0, err
	}
	return capture.SessionVolume(x.helper, pid)
}

func (x mixer) SetVolume(v float64) error {
	pid, err := x.pid()
	if err != nil {
		return err
	}
	return capture.SetSessionVolume(x.helper, pid, v)
}

// Probe checks what the Windows backends need.
func (b Backends) Probe(t target.Target) []proto.Check {
	build := capture.WindowsBuild()
	checks := []proto.Check{{ID: proto.CheckWindows, Name: "Windows 10 2004 or later", OK: capture.LoopbackSupported(build), Detail: fmt.Sprintf("build %d", build), Args: []string{fmt.Sprint(build)}}}
	if p, err := capture.FindTapHelper(b.TapHelper); err != nil {
		c := proto.Check{ID: proto.CheckHelper, Name: "capture helper", OK: false, Detail: err.Error()}
		if errors.Is(err, capture.ErrTapHelperNotFound) {
			c.Args = []string{"missing"}
		}
		checks = append(checks, c)
	} else {
		checks = append(checks, proto.Check{ID: proto.CheckHelper, Name: "capture helper", OK: true, Detail: p, Args: []string{p}})
	}
	_, running := target.FindProcess(t)
	return append(checks, mediaSessionsCheck(meta.SMTCAnswers(), running, t.IsDefault(), func() (bool, []string, error) { return meta.SMTCSessionOf(t) }))
}

// mediaSessionsCheck is the media session API answering, and when the
// player runs, the player's own session in it: without one, the player
// tells Windows nothing of what it plays (#960). isDefault is the player
// the build records by default, whose setting the window can name.
func mediaSessionsCheck(answers error, running, isDefault bool, sessionOf func() (bool, []string, error)) proto.Check {
	c := proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions"}
	if answers != nil {
		c.Detail = answers.Error()
		return c
	}
	c.OK, c.Detail = true, "reads what plays through the media session API"
	if !running {
		return c
	}
	found, apps, err := sessionOf()
	if err != nil {
		c.OK, c.Detail = false, err.Error()
		return c
	}
	if !found {
		c.OK = false
		why := "no_session"
		c.Detail = "the player runs but publishes no media session; sessions: " + meta.SessionsText(apps)
		if meta.NoAppID(apps) {
			why = proto.NoAppID
			c.Detail = "the player runs, and Windows lists a media session with no app id, which cannot be matched to the player; sessions: " + meta.SessionsText(apps)
		}
		whose := "other_player"
		if isDefault {
			whose = proto.DefaultPlayer
		}
		c.Args = append([]string{why, whose}, apps...)
	}
	return c
}
