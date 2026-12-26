//go:build !release

package platform

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"testing"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/target"
)

func TestFakeBackends(t *testing.T) {
	tl, err := fake.Load(filepath.Join("..", "..", "testdata", "timelines", "basic.json"))
	if err != nil {
		t.Fatal(err)
	}
	f := Fake{Timeline: tl}
	c, np, err := f.New(target.Target{})
	if err != nil || c == nil || np == nil {
		t.Fatalf("New: %v %v %v", c, np, err)
	}
	c.Close()
	if checks := f.Probe(target.Target{}); len(checks) != 1 || !checks[0].OK || checks[0].Detail != "basic" {
		t.Errorf("checks %+v", checks)
	}
}

// The timeline's actions are sent when the stream reaches them: to the
// player itself without the recorder's Control.
func TestFakeSendsTheTimelinesActions(t *testing.T) {
	tl, err := fake.Load(filepath.Join("..", "..", "testdata", "timelines", "control.json"))
	if err != nil {
		t.Fatal(err)
	}
	var logged []string
	f := Fake{Timeline: tl, Logf: func(format string, a ...any) { logged = append(logged, fmt.Sprintf(format, a...)) }}
	c, np, err := f.New(target.Target{})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	ctx := context.Background()
	events, err := np.Watch(ctx, target.Target{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Open(ctx, target.Target{}); err != nil {
		t.Fatal(err)
	}
	var played int64
	for frames := c.Frames(); frames != nil; {
		select {
		case ch, ok := <-frames:
			if !ok {
				frames = nil
				break
			}
			played += int64(len(ch.Data) / ch.Format.FrameBytes())
		case <-events:
		}
	}
	if got := c.(*fake.Backend).Player().Commands(); !slices.Equal(got, []string{"next"}) {
		t.Errorf("the player was sent %v, want [next]", got)
	}
	if want := []string{"timeline: player.control next at 10000 ms"}; !slices.Equal(logged, want) {
		t.Errorf("logged %q, want %q", logged, want)
	}
	// The first track's 30 s stop at 10 s: the stream is 32.5 s long
	// (10 s, then the second track, its gap and the tail), not 53 s.
	if ms := tl.Format().MsFromFrames(played); ms < 32500 || ms > 32600 {
		t.Errorf("the player played %d ms, want 32500", ms)
	}
}

// The window words the fake player's check as the recorder does.
func TestTheWindowWordsTheFakePlayersCheckAsTheRecorder(t *testing.T) {
	wordedAsTheRecorder(t, Fake{Timeline: &fake.Timeline{Name: "two tracks"}}.Probe(target.Target{}))
}
