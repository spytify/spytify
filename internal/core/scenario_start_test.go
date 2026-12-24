package core

import (
	"testing"
	"time"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/pkg/proto"
)

// A session can begin on a track the player had paused 980 ms in, as a
// real player plays before Spytify records it: the timeline's start puts
// the fake player there. Asked to start it over, the session records it
// from its start (#814), then the next track.
func TestASessionBeginsOnATrackPausedJustIn(t *testing.T) {
	tl := loadTimeline(t, "paused-start")
	s := newScenario(t, tl, nil)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(10 * time.Second); s.core.Status().State != proto.StatePaused; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the session never saw the player paused: %s\nlog:\n%s", s.core.Status().State, s.logs)
		}
	}
	if err := s.core.Control(proto.CmdRestart); err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { s.core.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Minute):
		t.Fatalf("session did not end; log:\n%s", s.logs)
	}
	if problems := fake.Verify(tl, tl.Expect, -1, s.out, s.events.all()); len(problems) > 0 {
		for _, p := range problems {
			t.Error(p)
		}
		t.Logf("log:\n%s", s.logs)
	}
}
