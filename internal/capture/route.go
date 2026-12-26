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
	mu sync.Mutex
	// pid and cable are the player sent to the cable, 0 for none.
	pid   int
	cable string
	// own is the output it had, "" when the user had put it on the cable.
	own string
	// on is set from Engage to Restore: Recover leaves a session's alone.
	on bool
	// told is set once this session has said it has no cable.
	told bool

	// run starts the capture helper for pid with args and returns what it
	// prints; tests replace it.
	run func(helper string, pid int, args ...string) (string, error)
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

// noRoute stands for no cable, and for the default output.
const noRoute = "-"

// Engage sends pid to the cable and returns the cable's id, or "" when the
// player stays where it is: a session records it there all the same. own is
// the output to give back, for the helper to do it when spytifyd is gone. It is
// called before each run of the helper, and asks Windows again only for
// another pid.
func (r *Router) Engage(o Route, pid int) (to, own string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.on = true
	if r.pid == pid {
		return r.cable, r.own
	}
	r.pid, r.cable, r.own = pid, "", ""
	cable, plays, err := r.read(o, pid)
	switch {
	case err != nil:
		o.Logf("the player stays on its own output: %v", err)
		return "", ""
	case cable == noRoute:
		if !r.told {
			o.Logf("player.protect_output needs a virtual cable, and none is installed (www.vb-cable.com); the player stays on its own output")
			r.told = true
		}
		return "", ""
	}
	if strings.EqualFold(plays, cable) {
		// Left there by a crash, with its file, or chosen by the user.
		r.cable, r.own = cable, o.saved()
		return cable, r.own
	}
	if err := o.save(plays); err != nil {
		o.Logf("the player stays on its own output, which could not be saved: %v", err)
		return "", ""
	}
	if _, err := r.run(o.Helper, pid, "--set-route", cable); err != nil {
		o.Logf("the player stays on its own output: %v", err)
		if err := r.back(o, pid); err != nil {
			o.Logf("%v", err)
		}
		return "", ""
	}
	o.Logf("the player plays to the virtual cable for the session")
	r.cable, r.own = cable, plays
	return cable, plays
}

// Restore gives pid, 0 when the player does not run, its own output back at
// the end of a session. Until it runs, the file waits for Recover.
func (r *Router) Restore(o Route, pid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.on, r.told, r.pid, r.cable, r.own = false, false, 0, "", ""
	r.restore(o, pid)
}

// Recover does it for a player an earlier run left on the cable.
func (r *Router) Recover(o Route, pid int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.on {
		r.restore(o, pid)
	}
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
