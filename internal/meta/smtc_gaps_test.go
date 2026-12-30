package meta

import (
	"maps"
	"testing"
	"time"
)

// A moment with no timeline is said with what the session said at its
// first read, and how long it lasted from there.
func TestANoTimelineKeepsItsFirstRead(t *testing.T) {
	old := noTimelineFor
	noTimelineFor = time.Hour
	t.Cleanup(func() { noTimelineFor = old })
	t0 := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	var g noTimeline
	for i, p := range []playerPoll{
		{skip: true, noTimeline: true, State: "playing", app: "Vendor.Player"},
		{skip: true, noTimeline: true, State: "paused", app: "Other.App"},
	} {
		if e, ok := g.next(p, t0.Add(time.Duration(i)*time.Second)); ok {
			t.Fatalf("read %d: %+v", i+1, e)
		}
	}
	e, ok := g.next(playerPoll{Running: true}, t0.Add(3*time.Second))
	want := map[string]string{"smtc.reads": "2", "smtc.gap_ms": "3000", "smtc.back": "yes", "smtc.state": "playing", "smtc.app": "Vendor.Player"}
	if !ok || e.Kind != NoTimeline || e.PositionMs != -1 || !maps.Equal(e.Facts, want) {
		t.Fatalf("%v %+v, want the facts %v", ok, e, want)
	}
}

// A read that says nothing of the player, a session with no timeline or no
// playback info, is a session there: a missing one said is over.
func TestASkippedReadEndsAMissingSession(t *testing.T) {
	n := &noSession{reported: true}
	running := func() bool { return true }
	apps := func() ([]string, error) { return nil, nil }
	e, ok := n.next(playerPoll{skip: true}, time.Now(), running, apps)
	if !ok || e.Kind != MediaSessionFound {
		t.Fatalf("%v %+v, want the session found", ok, e)
	}
	if e, ok := n.next(playerPoll{skip: true}, time.Now(), running, apps); ok {
		t.Fatalf("said twice: %+v", e)
	}
}
