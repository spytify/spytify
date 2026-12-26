//go:build windows || linux

package awake

// reason is what the system shows for the hold, as in powercfg /requests.
const reason = "Spytify is recording"
