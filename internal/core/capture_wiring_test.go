package core

import (
	"context"
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

// healthyBackend is the fake player's backend, its capture saying what it
// knows of itself, as the Windows helper and PipeWire do
// (capture.Healther).
type healthyBackend struct{ *fake.Backend }

func (healthyBackend) Health() map[string]string {
	return map[string]string{"capture.backend": "fake", "capture.restarts": "2"}
}

type healthyBackends struct{ b healthyBackend }

func (f healthyBackends) New(target.Target) (capture.Capture, meta.NowPlaying, error) {
	return f.b, f.b, nil
}
func (healthyBackends) Probe(target.Target) []proto.Check { return nil }

// The session Core starts reports, on a stall or a silence, what its
// capture says of itself (#763) and, on a silence, how long ago the
// computer woke from sleep (#809). The session tests give their sessions
// both; this one checks that Core does.
func TestCoreGivesItsSessionTheCapturesHealthAndTheWake(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	dir := t.TempDir()
	store := testStore(t, dir, map[string]any{"output.dir": filepath.Join(dir, "out")})
	player, err := fake.NewPlayer(loadTimeline(t, "basic"), true)
	if err != nil {
		t.Fatal(err)
	}
	log, _ := NewLogger("", nil)
	c := New(Options{
		Env:      target.Env{Target: target.Target{ProcessNames: []string{"fakeplayer"}}, FFmpeg: "ffmpeg", StateDir: filepath.Join(dir, "state")},
		Store:    store,
		Log:      log,
		Backends: healthyBackends{healthyBackend{fake.NewBackend(player)}},
		FindProcess: func(target.Target) (target.Process, bool) {
			return target.Process{PID: 7, Name: "fakeplayer"}, true
		},
	})
	c.SetBroadcaster((&recorder{}).add)
	// The computer slept two hours, then woke just now.
	now := time.Now()
	c.wakes.tick(now.Add(-2 * time.Hour))
	c.wakes.tick(now)

	if _, err := c.Handle(context.Background(), proto.MethodSessionStart, nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		stop, _ := json.Marshal(proto.SessionStopParams{Now: true})
		c.Handle(context.Background(), proto.MethodSessionStop, stop)
		c.Wait()
	}()
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s == nil {
		t.Fatal("no session runs after session.start")
	}
	if s.deps.health == nil {
		t.Error("the session has nothing of what its capture says of itself")
	} else if got, want := s.deps.health(), (healthyBackend{}).Health(); !maps.Equal(got, want) {
		t.Errorf("what the capture says of itself, as the session has it: %v, want %v", got, want)
	}
	if s.deps.sinceWake == nil {
		t.Error("the session cannot tell when the computer woke")
	} else if d, ok := s.deps.sinceWake(); !ok || d < 0 || d > time.Minute {
		t.Errorf("since the computer woke, as the session has it: %s %v; want under a minute, true", d, ok)
	}
}
