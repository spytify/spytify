package capture

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeWindows is the output Windows remembers for the player.
type fakeWindows struct {
	cable, plays string
	refuse       string // an output it refuses
	calls        int
}

func (w *fakeWindows) run(_ string, _ int, args ...string) (string, error) {
	w.calls++
	switch args[0] {
	case "--get-route":
		return fmt.Sprintf("cable %s\r\nplays %s\r\n", w.cable, w.plays), nil
	case "--set-route":
		if args[1] == w.refuse {
			return "", errors.New("refused")
		}
		w.plays = args[1]
		return "", nil
	}
	return "", errors.New("unknown call")
}

func newRoute(t *testing.T, w *fakeWindows) (*Router, Route) {
	return &Router{run: w.run}, Route{State: filepath.Join(t.TempDir(), "state", "route.json"), Logf: t.Logf}
}

// engage is Engage's cable and output to give back.
func engage(r *Router, o Route, pid int) (cable, own string) {
	e := r.Engage(o, pid)
	return e.Cable, e.Own
}

func saved(o Route) bool {
	_, err := os.Stat(o.State)
	return err == nil
}

func TestRouterGoesToTheCableAndBack(t *testing.T) {
	for _, own := range []string{"-", "{headset}"} {
		w := &fakeWindows{cable: "{cable}", plays: own}
		r, o := newRoute(t, w)
		if got, back := engage(r, o, 7); got != "{cable}" || back != own || w.plays != "{cable}" {
			t.Fatalf("from %s: engaged %q, to give %q back, the player on %s", own, got, back, w.plays)
		}
		if !saved(o) {
			t.Fatalf("from %s: nothing to go back to is saved", own)
		}
		calls := w.calls
		if got, _ := engage(r, o, 7); got != "{cable}" || w.calls != calls {
			t.Error("the same player was sent twice")
		}
		r.Recover(o, 7)
		if w.plays != "{cable}" {
			t.Error("Recover ended a running session's route")
		}
		r.Restore(o, 7)
		if w.plays != own || saved(o) {
			t.Errorf("after the session: on %s, want %s; file left: %v", w.plays, own, saved(o))
		}
	}
}

func TestRouterRecoversAfterACrash(t *testing.T) {
	w := &fakeWindows{cable: "{cable}", plays: "{headset}"}
	r, o := newRoute(t, w)
	r.Engage(o, 7)

	// The next run records at once: the first output is still the saved one.
	next := &Router{run: w.run}
	if _, back := engage(next, o, 8); back != "{headset}" {
		t.Errorf("the output to give back after a crash is %q", back)
	}
	next.Restore(o, 8)
	if w.plays != "{headset}" || saved(o) {
		t.Errorf("a session after a crash left the player on %s", w.plays)
	}

	// Or only starts, with the player closed at first.
	r, o = newRoute(t, w)
	r.Engage(o, 7)
	next = &Router{run: w.run}
	next.Recover(o, 0)
	if !saved(o) {
		t.Fatal("the saved output was dropped with no player to give it to")
	}
	next.Recover(o, 9)
	if w.plays != "{headset}" || saved(o) {
		t.Errorf("Recover left the player on %s", w.plays)
	}
}

func TestRouterKeepsTheUsersChoices(t *testing.T) {
	// Another output chosen during the session.
	w := &fakeWindows{cable: "{cable}", plays: "-"}
	r, o := newRoute(t, w)
	r.Engage(o, 7)
	w.plays = "{speakers}"
	r.Restore(o, 7)
	if w.plays != "{speakers}" || saved(o) {
		t.Errorf("the user's new output became %s", w.plays)
	}
	// The cable itself, chosen before it.
	w = &fakeWindows{cable: "{cable}", plays: "{CABLE}"}
	r, o = newRoute(t, w)
	if got, back := engage(r, o, 7); got != "{cable}" || back != "" {
		t.Error("a player already on the cable is not recorded from it")
	}
	r.Restore(o, 7)
	if w.plays != "{CABLE}" {
		t.Errorf("a player the user put on the cable went to %s", w.plays)
	}
}

func TestRouterLeavesThePlayerWhenItCannotRoute(t *testing.T) {
	for name, w := range map[string]*fakeWindows{
		"no cable": {cable: "-", plays: "-"},
		"refused":  {cable: "{cable}", plays: "-", refuse: "{cable}"},
	} {
		r, o := newRoute(t, w)
		if got, _ := engage(r, o, 7); got != "" || w.plays != "-" || saved(o) {
			t.Errorf("%s: engaged %q, on %s, file left: %v", name, got, w.plays, saved(o))
		}
	}
	// No undo, no route.
	w := &fakeWindows{cable: "{cable}", plays: "-"}
	r, o := newRoute(t, w)
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	o.State = filepath.Join(file, "route.json")
	if got, _ := engage(r, o, 7); got != "" || w.plays != "-" {
		t.Errorf("routed to %q with nowhere to save the way back", w.plays)
	}
}

func TestRouterFallsBackToTheDefaultOutput(t *testing.T) {
	// The saved output, a headset, is gone when the session ends.
	w := &fakeWindows{cable: "{cable}", plays: "{headset}"}
	r, o := newRoute(t, w)
	r.Engage(o, 7)
	w.refuse = "{headset}"
	r.Restore(o, 7)
	if w.plays != "-" || saved(o) {
		t.Errorf("the player stays on %s", w.plays)
	}
	// The cable was uninstalled meanwhile.
	w = &fakeWindows{cable: "{cable}", plays: "{headset}"}
	r, o = newRoute(t, w)
	r.Engage(o, 7)
	w.cable = "-"
	r.Restore(o, 7)
	if w.plays != "{headset}" {
		t.Errorf("the player stays on %s", w.plays)
	}
}

// A player found before it has an audio session, as one is just after it
// starts: Windows says nothing of its output yet (the helper's exit status
// 4). The run waits for its session, and the next asks again.
func TestRouterAsksAgainOnceThePlayerHasASession(t *testing.T) {
	w := &fakeWindows{cable: "{cable}", plays: "-"}
	r, o := newRoute(t, w)
	sessionless := true
	r.run = func(h string, pid int, args ...string) (string, error) {
		if sessionless && args[0] == "--get-route" {
			return "", ErrNoSession
		}
		return w.run(h, pid, args...)
	}
	if e := r.Engage(o, 7); e.Cable != "" || !e.Wait || w.plays != "-" || saved(o) {
		t.Fatalf("with no session: %+v, the player on %s, file left: %v", e, w.plays, saved(o))
	}
	sessionless = false
	if got, back := engage(r, o, 7); got != "{cable}" || back != "-" || w.plays != "{cable}" {
		t.Errorf("once it has a session: engaged %q, to give %q back, the player on %s", got, back, w.plays)
	}
}

// The helper ends a run that waits for the player's session as soon as the
// player has one. Should Windows still give no output for it then, a run
// that waited again would end at once, and the helper would start over and
// over: the player is waited for once, and asked again at each run.
func TestRouterWaitsOnceForAPlayersSession(t *testing.T) {
	w := &fakeWindows{cable: "{cable}", plays: "-"}
	r, o := newRoute(t, w)
	reads := 0
	r.run = func(h string, pid int, args ...string) (string, error) {
		if args[0] == "--get-route" {
			reads++
			return "", ErrNoSession
		}
		return w.run(h, pid, args...)
	}
	if e := r.Engage(o, 7); !e.Wait {
		t.Fatalf("the first run does not wait for the player's session: %+v", e)
	}
	for run := 2; run <= 3; run++ {
		if e := r.Engage(o, 7); e.Wait || e.Cable != "" {
			t.Errorf("run %d: %+v, want no wait and no cable", run, e)
		}
	}
	if reads != 3 || w.plays != "-" || saved(o) {
		t.Errorf("Windows asked %d times, want 3; the player on %s, file left: %v", reads, w.plays, saved(o))
	}
	if e := r.Engage(o, 8); !e.Wait {
		t.Errorf("another player is not waited for: %+v", e)
	}
}

// Any read that fails is tried again at the next run of the helper.
func TestRouterAsksAgainAfterAFailedRead(t *testing.T) {
	w := &fakeWindows{cable: "{cable}", plays: "{headset}"}
	r, o := newRoute(t, w)
	failing := true
	r.run = func(h string, pid int, args ...string) (string, error) {
		if failing && args[0] == "--get-route" {
			return "", errors.New("exit status 1: spytify-tap: AudioPolicyConfig failed (0x80004005)")
		}
		return w.run(h, pid, args...)
	}
	if e := r.Engage(o, 7); e.Cable != "" || e.Wait {
		t.Fatalf("with a failed read: %+v", e)
	}
	failing = false
	if got, back := engage(r, o, 7); got != "{cable}" || back != "{headset}" || w.plays != "{cable}" {
		t.Errorf("at the next run: engaged %q, to give %q back, the player on %s", got, back, w.plays)
	}
}

// The helper may be slow to answer. No lock is held while it runs: Recover,
// which comes from the recorder's watch of the player, never waits for it,
// and Restore waits for its turn, then gives the output back.
func TestRouterHoldsNoLockWhileTheHelperRuns(t *testing.T) {
	w := &fakeWindows{cable: "{cable}", plays: "{headset}"}
	r, o := newRoute(t, w)
	asked, answer := make(chan struct{}), make(chan struct{})
	first := true
	r.run = func(h string, pid int, args ...string) (string, error) {
		if first && args[0] == "--get-route" {
			first = false
			close(asked)
			<-answer
		}
		return w.run(h, pid, args...)
	}
	engaged := make(chan Engaged, 1)
	go func() { engaged <- r.Engage(o, 7) }()
	<-asked

	recovered := make(chan struct{})
	go func() {
		r.Recover(o, 7)
		close(recovered)
	}()
	select {
	case <-recovered:
	case <-time.After(5 * time.Second):
		close(answer)
		t.Fatal("Recover waits for the helper Engage runs")
	}
	restored := make(chan struct{})
	go func() {
		r.Restore(o, 7)
		close(restored)
	}()
	select {
	case <-restored:
		t.Error("Restore did not wait for Engage's turn")
	case <-time.After(100 * time.Millisecond):
	}
	close(answer)
	if e := <-engaged; e.Cable != "{cable}" || e.Own != "{headset}" {
		t.Errorf("engaged %+v", e)
	}
	select {
	case <-restored:
	case <-time.After(5 * time.Second):
		t.Fatal("Restore never took its turn")
	}
	if w.plays != "{headset}" || saved(o) {
		t.Errorf("after the session: the player on %s, file left: %v", w.plays, saved(o))
	}
}

func TestEngagedTellsTheHelper(t *testing.T) {
	for _, c := range []struct {
		e    Engaged
		want string
	}{
		{Engaged{Cable: "{cable}", Own: "-"}, "--cable {cable} --back -"},
		{Engaged{Cable: "{cable}", Own: "{headset}"}, "--cable {cable} --back {headset}"},
		{Engaged{Cable: "{cable}"}, "--cable {cable}"},
		{Engaged{Wait: true}, "--wait-session"},
		{Engaged{}, ""},
	} {
		if got := strings.Join(c.e.Args(), " "); got != c.want {
			t.Errorf("%+v: %q, want %q", c.e, got, c.want)
		}
	}
}
