package platform

import (
	"context"
	"fmt"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/ui/model"
)

// Every check has a name, and one that fails says what to fix: the Logs
// tab shows them as they are.
func TestProbeSaysWhatToFix(t *testing.T) {
	checks := Backends{TapHelper: filepath.Join(t.TempDir(), "no-such-helper")}.Probe(target.Target{})
	if len(checks) == 0 {
		t.Fatal("no checks")
	}
	helper := false
	for _, c := range checks {
		if c.Name == "" || (!c.OK && c.Detail == "") {
			t.Errorf("check %+v", c)
		}
		if c.Name == "capture helper" {
			helper = true
			if c.OK {
				t.Errorf("a missing helper passed: %+v", c)
			}
		}
	}
	if (runtime.GOOS == "darwin" || runtime.GOOS == "windows") && !helper {
		t.Errorf("no capture helper check in %+v", checks)
	}
}

func TestBackendsWithoutHooks(t *testing.T) {
	var b Backends
	if b.mute() {
		t.Error("muted with no setting")
	}
	if b.keepAwake() {
		t.Error("the helper keeps the computer awake with no setting")
	}
	b.logf("no Logf: %d", 1)
	b.MuteOutput = func() bool { return true }
	var got string
	b.Logf = func(f string, a ...any) { got = f }
	if !b.mute() {
		t.Error("not muted")
	}
	b.KeepAwake = func() bool { return true }
	if !b.keepAwake() {
		t.Error("the helper is not asked to keep the computer awake")
	}
	if b.logf("hello"); got != "hello" {
		t.Errorf("logf passed %q", got)
	}
}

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

// The window words a check from its ID and Args (model.CheckName and
// CheckDetail): it must read as the recorder's own name and detail, here
// for the checks this system makes.
func TestTheWindowWordsEachCheckAsTheRecorder(t *testing.T) {
	checks := Backends{TapHelper: filepath.Join(t.TempDir(), "no-such-helper")}.Probe(target.Target{})
	checks = append(checks, Fake{Timeline: &fake.Timeline{Name: "two tracks"}}.Probe(target.Target{})...)
	checks = append(checks, ratesChecks()...)
	for _, c := range checks {
		if c.ID == "" {
			t.Errorf("%q has no ID", c.Name)
		}
		if got := model.CheckDetail(c, runtime.GOOS); got != c.Detail {
			t.Errorf("%s reads %q, the recorder says %q", c.ID, got, c.Detail)
		}
		if got := model.CheckName(c); c.OK && got != c.Name {
			t.Errorf("a passing %s is named %q, the recorder says %q", c.ID, got, c.Name)
		}
	}
}
