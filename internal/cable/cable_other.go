//go:build !windows

package cable

// Missing says whether VB-CABLE is missing: only Windows is asked here. On
// macOS the recorder says so in its log when a session starts, and Linux
// needs no cable of VB-Audio's.
func Missing() bool { return false }
