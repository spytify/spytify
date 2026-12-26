//go:build !windows

package cable

// Offered says whether VB-CABLE is missing and this build can install it:
// only on Windows.
func Offered() bool { return false }

// Install does nothing here.
func Install() error { return nil }
