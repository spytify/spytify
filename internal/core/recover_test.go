package core

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
)

type recoverable struct {
	healthyBackends
	got chan target.Target
}

func (r recoverable) Recover(t target.Target) { r.got <- t }

// When the player appears and nothing records, what a crash changed of it is
// put back.
func TestThePlayerIsPutBackWhenItAppears(t *testing.T) {
	dir := t.TempDir()
	log, _ := NewLogger("", nil)
	r := recoverable{got: make(chan target.Target, 2)}
	var runs atomic.Bool
	c := New(Options{Env: target.Env{StateDir: dir}, Store: testStore(t, dir, nil), Log: log, Backends: r,
		FindProcess: func(target.Target) (target.Process, bool) { return target.Process{PID: 7}, runs.Load() }})
	c.pollTarget()
	if len(r.got) != 0 {
		t.Error("put back with no player")
	}
	runs.Store(true)
	c.pollTarget()
	select {
	case <-r.got:
	case <-time.After(5 * time.Second):
		t.Error("the player appeared and was not put back")
	}
}

type launchRecoverable struct {
	healthyBackends
	got chan struct{}
}

func (r launchRecoverable) RecoverAtLaunch() { r.got <- struct{}{} }

// What a crash left of the system's own output, as the default output macOS
// sends to the virtual cable, is put back as the recorder starts, though the
// player does not run: every app is silent until then.
func TestTheSystemsOutputIsPutBackAtLaunch(t *testing.T) {
	dir := t.TempDir()
	log, _ := NewLogger("", nil)
	r := launchRecoverable{got: make(chan struct{}, 2)}
	c := New(Options{Env: target.Env{StateDir: dir}, Store: testStore(t, dir, nil), Log: log, Backends: r,
		FindProcess: func(target.Target) (target.Process, bool) { return target.Process{}, false }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go c.WatchTarget(ctx)
	select {
	case <-r.got:
	case <-time.After(5 * time.Second):
		t.Fatal("the system's output was not put back at launch")
	}
}
