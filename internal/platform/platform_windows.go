//go:build windows

package platform

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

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
	x := &mixer{t: t, logf: b.logf, zeroed: map[string]bool{}}
	c, err := capture.NewWindows(b.TapHelper, target.FindProcess, x.giveBack, b.logf)
	if err != nil {
		return nil, nil, err
	}
	m := meta.NewSMTC()
	m.Logf = b.logf
	m.Capture = b.SessionCapture
	m.Running = func() bool { _, ok := target.FindProcess(t); return ok }
	m.Target(t)
	if helper, err := capture.FindTapHelper(b.TapHelper); err == nil {
		x.helper, x.capture = helper, c
		m.Mixer = x
	}
	return c, m, nil
}

// mixer reaches the player's audio sessions through spytify-tap.exe: the
// capture's run reports the volume as it changes, and a run of its own
// reads or sets it once.
//
// Windows keeps a volume set on the player's session for the player on that
// output, and its next session there starts from it. A 0 set on an output
// that is gone when the volume is given back, such as a headset asleep, or
// on a session the player left there and that is gone, stays: the player
// plays silently when it comes back there (#1147). So the mixer keeps the
// outputs a 0 was set on and no volume since, and gives them the volume set
// since then each time the player plays.
type mixer struct {
	helper  string
	t       target.Target
	capture *capture.Helper
	logf    func(format string, args ...any)

	// mu keeps one volume set at a time, and what they left: zeroed, and
	// back, the volume set since the last 0, or 0 while that 0 holds.
	mu     sync.Mutex
	zeroed map[string]bool
	back   float64
}

func (x *mixer) Volumes() <-chan float64 { return x.capture.Volumes() }

func (x *mixer) pid() (int, error) {
	p, ok := target.FindProcess(x.t)
	if !ok {
		return 0, meta.ErrNoPlayer
	}
	return p.PID, nil
}

func (x *mixer) Volume() (float64, error) {
	pid, err := x.pid()
	if err != nil {
		return 0, err
	}
	return capture.SessionVolume(x.helper, pid)
}

func (x *mixer) SetVolume(v float64) error {
	pid, err := x.pid()
	if err != nil {
		return err
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	// With no session, as a player paused, the volume set reaches no
	// output: the outputs a 0 is on get it once the player plays.
	set, err := capture.SetSessionVolume(x.helper, pid, v)
	if err != nil && !errors.Is(err, capture.ErrNoSession) {
		return err
	}
	x.back = v
	for _, o := range set {
		if v == 0 {
			x.zeroed[o] = true
		} else {
			delete(x.zeroed, o)
		}
	}
	return err
}

// giveBack sets the volume set since the last 0 on the outputs that 0 is
// still on, where the player has a session now.
func (x *mixer) giveBack() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.back == 0 || len(x.zeroed) == 0 {
		return
	}
	pid, err := x.pid()
	if err != nil {
		return
	}
	set, err := capture.SetSessionVolume(x.helper, pid, x.back, slices.Sorted(maps.Keys(x.zeroed))...)
	if err != nil {
		return
	}
	for _, o := range set {
		delete(x.zeroed, o)
	}
	x.logf("the player's volume is given back, %.0f%%, on an output left at 0 while it was gone", x.back*100)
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
