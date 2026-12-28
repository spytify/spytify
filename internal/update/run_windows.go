package update

import (
	"context"
	"os"
	"path/filepath"

	"github.com/spytify/spytify/internal/osopen"
)

// appDir is the folder this app runs from.
func appDir() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// Possible says whether this copy can update itself: a release with a key,
// in the folder its zip was unpacked to, which it can write to. Elsewhere,
// as in Program Files, the app opens the download page.
func Possible() bool {
	dir := appDir()
	if _, err := publicKey(); err != nil || dir == "" {
		return false
	}
	if _, err := os.Stat(filepath.Join(dir, "spytifyd.exe")); err != nil {
		return false
	}
	f, err := os.CreateTemp(dir, ".write-*")
	if err != nil {
		return false
	}
	f.Close()
	return os.Remove(f.Name()) == nil
}

// Run updates this copy to release tag. ready is called once everything is
// downloaded and checked: it closes the recorder, or says no. When Run
// returns nil, the app must quit: the new one starts.
func Run(ctx context.Context, tag string, ready func() error) error {
	dir := appDir()
	if err := Standalone(ctx, tag, dir, ready); err != nil {
		return err
	}
	return osopen.Open(filepath.Join(dir, "Spytify.exe"))
}
