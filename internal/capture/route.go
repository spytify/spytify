package capture

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Router sends the player to a virtual cable while a session records, for
// player.protect_output, and back to the output it had. Windows remembers an
// app's output, across restarts too: the one to go back to is saved in a
// file before anything changes, so that a crash does not leave the player
// silent for good.
type Router struct {
	// mu guards what follows, and is never held while a helper runs.
	mu sync.Mutex
	// pid is the player whose route is settled, 0 for none: cable is the
	// cable it was sent to, "" for none.
	pid   int
	cable string
	// own is the output it had, "" when the user had put it on the cable.
	own string
	// on is set from Engage to Restore: Recover leaves a session's alone.
	on bool
	// told is set once this session has said it has no cable; waited is
	// the player the helper was asked to wait for (--wait-session), once:
	// a run that ended at once would start over and over.
	told   bool
	waited int
	// busy is set while Engage, Restore or Recover asks the helper: they
	// take turns, as Windows' answer to one changes what the next does.
	// Recover skips its turn; free wakes the others.
	busy bool
	free *sync.Cond

	// run starts the capture helper for pid with args and returns what it
	// prints; tests replace it.
	run func(helper string, pid int, args ...string) (string, error)
}

// turn waits until no helper runs for the Router, then takes the turn. mu
// is held, and released while it waits.
func (r *Router) turn() {
	if r.free == nil {
		r.free = sync.NewCond(&r.mu)
	}
	for r.busy {
		r.free.Wait()
	}
	r.busy = true
}

// done gives the turn back.
func (r *Router) done() {
	r.mu.Lock()
	r.busy = false
	if r.free != nil {
		r.free.Broadcast()
	}
	r.mu.Unlock()
}

// Route is what a Router needs of a session.
type Route struct {
	Helper string
	// State is the file that keeps the player's own output.
	State string
	Logf  func(format string, args ...any)
}

type routeState struct {
	// Output is an endpoint id, "-" for the default output.
	Output string `json:"output"`
}

// ErrNoSession means the player has not opened an audio session yet: it
// has played nothing since it started. The helper says so with exit status
// 4.
var ErrNoSession = errors.New("the player has no audio session yet")

// noRoute stands for no cable, and for the default output.
const noRoute = "-"

// Engaged is what Engage did for a run of the capture helper.
type Engaged struct {
	// Cable is the cable's id, "" when the player stays where it is: a
	// session records it there all the same.
	Cable string
	// Own is the output to give back, for the helper to do it when
	// spytifyd is gone; "" when the user had put the player on the cable.
	Own string
	// Wait is set when the player has no audio session yet, so Windows
	// says nothing of its output: the run ends once it has one, and the
	// next asks again.
	Wait bool
}

// Args are the capture helper's arguments for e.
func (e Engaged) Args() []string {
	switch {
	case e.Cable != "" && e.Own != "":
		return []string{"--cable", e.Cable, "--back", e.Own}
	case e.Cable != "":
		return []string{"--cable", e.Cable}
	case e.Wait:
		return []string{"--wait-session"}
	}
	return nil
}

// Engage sends pid to the cable. It is called before each run of the helper,
// and asks Windows again until the player's route is settled: once read,
// for that pid, but never when it could not be read.
func (r *Router) Engage(o Route, pid int) Engaged {
	r.mu.Lock()
	r.on = true
	r.turn()
	if r.pid == pid {
		e := Engaged{Cable: r.cable, Own: r.own}
		r.mu.Unlock()
		r.done()
		return e
	}
	r.pid, r.cable, r.own = 0, "", ""
	told, waited := r.told, r.waited == pid
	r.mu.Unlock()

	e, settled := r.engage(o, pid, told, waited)

	r.mu.Lock()
	if settled {
		r.pid, r.cable, r.own = pid, e.Cable, e.Own
	}
	if e.Wait {
		r.waited = pid
	}
	if !told && settled && e.Cable == "" {
		r.told = true
	}
	r.mu.Unlock()
	r.done()
	return e
}

// engage asks the helper for Engage, which holds the turn. settled is false
// when the route could not be read or changed, for the next run to try
// again.
func (r *Router) engage(o Route, pid int, told, waited bool) (e Engaged, settled bool) {
	cable, plays, err := r.read(o, pid)
	switch {
	case errors.Is(err, ErrNoSession) && !waited:
		o.Logf("the player has no audio session yet: it goes to the virtual cable once it has one")
		return Engaged{Wait: true}, false
	case errors.Is(err, ErrNoSession):
		// Waited for already: the next run asks again, but does not wait.
		o.Logf("the player stays on its own output for now: Windows gives no output for it yet")
		return Engaged{}, false
	case err != nil:
		o.Logf("the player stays on its own output for now: %v", err)
		return Engaged{}, false
	case cable == noRoute:
		if !told {
			o.Logf("player.protect_output needs a virtual cable, and none is installed (www.vb-cable.com); the player stays on its own output")
		}
		return Engaged{}, true
	}
	if strings.EqualFold(plays, cable) {
		// Left there by a crash, with its file, or chosen by the user.
		return Engaged{Cable: cable, Own: o.saved()}, true
	}
	if err := o.save(plays); err != nil {
		o.Logf("the player stays on its own output, which could not be saved: %v", err)
		return Engaged{}, false
	}
	if _, err := r.run(o.Helper, pid, "--set-route", cable); err != nil {
		o.Logf("the player stays on its own output for now: %v", err)
		if err := r.back(o, pid); err != nil {
			o.Logf("%v", err)
		}
		return Engaged{}, false
	}
	o.Logf("the player is sent to the virtual cable for the session; if it was already playing, it may move there only once restarted, and is recorded where it plays until then")
	return Engaged{Cable: cable, Own: plays}, true
}

// Restore gives pid, 0 when the player does not run, its own output back at
// the end of a session. Until it runs, the file waits for Recover.
func (r *Router) Restore(o Route, pid int) {
	r.mu.Lock()
	r.turn()
	r.on, r.told, r.waited, r.pid, r.cable, r.own = false, false, 0, 0, "", ""
	r.mu.Unlock()
	defer r.done()
	r.restore(o, pid)
}

// Recover does it for a player an earlier run left on the cable. It never
// waits: during a session, or while the helper is asked for another call, it
// does nothing, and the session's end gives the output back.
func (r *Router) Recover(o Route, pid int) {
	r.mu.Lock()
	if r.on || r.busy {
		r.mu.Unlock()
		return
	}
	r.turn()
	r.mu.Unlock()
	defer r.done()
	r.restore(o, pid)
}

func (r *Router) restore(o Route, pid int) {
	if _, err := os.Stat(o.State); err != nil || pid == 0 {
		return
	}
	if err := r.back(o, pid); err != nil {
		o.Logf("%v", err)
		return
	}
	o.Logf("the player has its own output back")
}

// back sends pid to the saved output, then removes the file.
func (r *Router) back(o Route, pid int) error {
	b, err := os.ReadFile(o.State)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("the player's own output: %w", err)
	}
	var s routeState
	if json.Unmarshal(b, &s) != nil || s.Output == "" {
		s.Output = noRoute
	}
	cable, plays, err := r.read(o, pid)
	if err != nil {
		return fmt.Errorf("the player may still play to the virtual cable: %w", err)
	}
	// On another output than the cable, the user chose it since: it stays.
	if cable == noRoute || strings.EqualFold(plays, cable) {
		_, err := r.run(o.Helper, pid, "--set-route", s.Output)
		if err != nil && s.Output != noRoute {
			// An output that is gone: the default one is heard.
			_, err = r.run(o.Helper, pid, "--set-route", noRoute)
		}
		if err != nil {
			return fmt.Errorf("the player may still play to the virtual cable: %w", err)
		}
	}
	return os.Remove(o.State)
}

// read asks the helper for the cable and the output the player has.
func (r *Router) read(o Route, pid int) (cable, plays string, err error) {
	out, err := r.run(o.Helper, pid, "--get-route")
	if err != nil {
		return "", "", err
	}
	for line := range strings.Lines(out) {
		key, id, _ := strings.Cut(strings.TrimSpace(line), " ")
		switch key {
		case "cable":
			cable = id
		case "plays":
			plays = id
		}
	}
	if cable == "" || plays == "" {
		return "", "", errors.New("the capture helper gave no output")
	}
	return cable, plays, nil
}

// saved is the output in the file, "" when there is none.
func (o Route) saved() string {
	b, err := os.ReadFile(o.State)
	if err != nil {
		return ""
	}
	var s routeState
	if json.Unmarshal(b, &s) != nil || s.Output == "" {
		return noRoute
	}
	return s.Output
}

func (o Route) save(output string) error {
	b, err := json.Marshal(routeState{Output: output})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(o.State), 0o700); err != nil {
		return err
	}
	return os.WriteFile(o.State, b, 0o600)
}
