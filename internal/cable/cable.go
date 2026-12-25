// Package cable installs VB-CABLE, the virtual sound device that
// player.protect_output records through on Windows, from the package beside
// the app (scripts/build-windows.sh). Its files are VB-Audio's, unchanged. The
// user asks for it in the app, Windows asks for an administrator and then to
// allow the driver, and VB-CABLE's own window stays hidden.
package cable

import "errors"

// ErrCancelled is what Install returns when the user said no to Windows.
var ErrCancelled = errors.New("the installation was cancelled")

// ErrNotSeen is what it returns when the setup ended and Windows shows no
// VB-CABLE yet, as before a restart.
var ErrNotSeen = errors.New("the output of VB-CABLE is not there yet")
