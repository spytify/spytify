//go:build !darwin

package crash

// Computer is the system's version and the computer's model: macOS only
// for now (computer_darwin.go).
func Computer() map[string]string { return nil }
