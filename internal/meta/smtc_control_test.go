package meta

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// noSMTC makes the media session API fail to open with err.
func noSMTC(t *testing.T, err error) {
	t.Helper()
	old := openSMTC
	openSMTC = func() (smtcAPI, error) { return nil, err }
	t.Cleanup(func() { openSMTC = old })
}

// Each command reaches the player's media session; a restart is awaited
// from before it is sent until it fails, and only a restart is.
func TestEachMediaSessionCommand(t *testing.T) {
	for _, cmd := range []proto.PlayerCmd{proto.CmdPlay, proto.CmdPause, proto.CmdNext, proto.CmdPrevious, proto.CmdRestart} {
		api := &fakeSMTC{replies: []error{nil}}
		useSMTC(t, api)
		m := NewSMTC()
		m.Target(target.Target{ProcessNames: []string{"Player.exe"}})
		if err := m.Control(cmd); err != nil {
			t.Errorf("%s: %v", cmd, err)
		}
		if !slices.Equal(api.controls, []proto.PlayerCmd{cmd}) {
			t.Errorf("%s: sent %v", cmd, api.controls)
		}
		if awaited := m.ask.by.Load() != 0; awaited != (cmd == proto.CmdRestart) {
			t.Errorf("%s: a restart awaited %v", cmd, awaited)
		}
	}

	// A command that fails leaves the restart awaited as it was; a
	// restart that fails is no longer awaited.
	api := &fakeSMTC{replies: []error{nil, errRefused, errRefused}}
	useSMTC(t, api)
	m := NewSMTC()
	m.Target(target.Target{ProcessNames: []string{"Player.exe"}})
	if err := m.Control(proto.CmdRestart); err != nil || m.ask.by.Load() == 0 {
		t.Fatalf("restart: %v, awaited %v", err, m.ask.by.Load() != 0)
	}
	if err := m.Control(proto.CmdNext); err == nil || m.ask.by.Load() == 0 {
		t.Errorf("next refused: %v, the restart awaited %v", err, m.ask.by.Load() != 0)
	}
	if err := m.Control(proto.CmdRestart); err == nil || m.ask.by.Load() != 0 {
		t.Errorf("restart refused: %v, awaited %v", err, m.ask.by.Load() != 0)
	}

	// The player running, a command it took is no missing session.
	useSMTC(t, &fakeSMTC{replies: []error{nil}})
	m = NewSMTC()
	m.Target(target.Target{ProcessNames: []string{"Player.exe"}})
	m.Running = func() bool { return true }
	if err := m.Control(proto.CmdNext); err != nil {
		t.Errorf("taken: %v", err)
	}
	// The sessions not listed, a session with no app id among what came
	// back is not said.
	useSMTC(t, &fakeSMTC{replies: []error{ErrNoPlayer}, sessions: []string{""}, appsErr: errors.New("busy")})
	if err := m.Control(proto.CmdNext); err != ErrNoMediaSession {
		t.Errorf("sessions unknown: %v", err)
	}

	noSMTC(t, errors.New("Class not registered"))
	if err := m.Control(proto.CmdNext); err == nil || err.Error() != "Class not registered" {
		t.Errorf("no API: %v", err)
	}
}

// The process names find the session: trimmed, lowercase, without .exe,
// and none empty, which every app id would contain.
func TestTheMediaSessionsPlayerNames(t *testing.T) {
	m := NewSMTC()
	m.Target(target.Target{ProcessNames: []string{" ", ".exe", " Player.EXE "}})
	if got := m.current(); !slices.Equal(got, []string{"player"}) {
		t.Errorf("names %q", got)
	}
	for _, c := range []struct {
		names []string
		want  bool
	}{
		{[]string{""}, false},
		{[]string{"", "player"}, true},
		{[]string{"other"}, false},
	} {
		if got := sessionOf("Vendor.Player_x!App", c.names); got != c.want {
			t.Errorf("sessionOf(%q) = %v, want %v", c.names, got, c.want)
		}
	}
}

// Without the media session API, the checks say why.
func TestTheChecksWithNoMediaSessionAPI(t *testing.T) {
	noSMTC(t, errors.New("Class not registered"))
	if err := SMTCAnswers(); err == nil || err.Error() != "Class not registered" {
		t.Errorf("answers: %v", err)
	}
	if found, apps, err := SMTCSessionOf(target.Target{ProcessNames: []string{"Player.exe"}}); found || apps != nil || err == nil || err.Error() != "Class not registered" {
		t.Errorf("session of: %v, %q, %v", found, apps, err)
	}
}

// The mixer's first volume is said, even 0; a watch that ends stops it,
// whether it waits for a volume or for its reader.
func TestTheMixerWatchSaysItsFirstVolume(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	volumes, out, done := make(chan float64), make(chan Event, 4), make(chan struct{})
	go func() {
		watchMixer(ctx, volumes, out)
		close(done)
	}()
	volumes <- 0
	volumes <- 0
	volumes <- 0.5
	for _, want := range []float64{0, 0.5} {
		select {
		case e := <-out:
			if e.Kind != VolumeChanged || e.Volume != want || e.PositionMs != -1 {
				t.Errorf("%+v, want the volume %v", e, want)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("no volume %v", want)
		}
	}
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the watch waiting for a volume did not end")
	}

	// Nobody reads: the watch waits to send, and ends there.
	ctx, cancel = context.WithCancel(context.Background())
	defer cancel()
	unread, done := make(chan Event), make(chan struct{})
	go func() {
		watchMixer(ctx, volumes, unread)
		close(done)
	}()
	volumes <- 0.5
	cancel()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the watch waiting to send did not end")
	}
}
