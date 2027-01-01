//go:build windows || darwin

package platform

import (
	"path/filepath"

	"github.com/spytify/spytify/internal/capture"
)

// router is the one route there is: a session's, or what a crash left.
var router = capture.NewRouter()

// routed is a capture that gives the player its own output back when it
// closes.
type routed struct {
	*capture.Helper
	back func()
}

func (r routed) Close() error {
	err := r.Helper.Close()
	r.back()
	return err
}

func (b Backends) route() (capture.Route, bool) {
	helper, err := capture.FindTapHelper(b.TapHelper)
	return capture.Route{Helper: helper, State: filepath.Join(b.StateDir, "route.json"), Logf: b.logf}, err == nil && b.StateDir != ""
}
