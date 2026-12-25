package capture

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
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

func saved(o Route) bool {
	_, err := os.Stat(o.State)
	return err == nil
}

func TestRouterGoesToTheCableAndBack(t *testing.T) {
	for _, own := range []string{"-", "{headset}"} {
		w := &fakeWindows{cable: "{cable}", plays: own}
		r, o := newRoute(t, w)
		if got, back := r.Engage(o, 7); got != "{cable}" || back != own || w.plays != "{cable}" {
			t.Fatalf("from %s: engaged %q, to give %q back, the player on %s", own, got, back, w.plays)
		}
		if !saved(o) {
			t.Fatalf("from %s: nothing to go back to is saved", own)
		}
		calls := w.calls
		if got, _ := r.Engage(o, 7); got != "{cable}" || w.calls != calls {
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
	if _, back := next.Engage(o, 8); back != "{headset}" {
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
	if got, back := r.Engage(o, 7); got != "{cable}" || back != "" {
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
		if got, _ := r.Engage(o, 7); got != "" || w.plays != "-" || saved(o) {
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
	if got, _ := r.Engage(o, 7); got != "" || w.plays != "-" {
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
