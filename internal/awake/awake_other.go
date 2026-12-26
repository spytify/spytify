//go:build !windows && !linux

package awake

// Hold does nothing here. On macOS, spytify-tap keeps the computer awake
// while it records: spytifyd is built without cgo, which the system's call
// needs.
func Hold() (release func(), err error) { return func() {}, nil }
