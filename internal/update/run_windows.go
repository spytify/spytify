package update

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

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

// installed says whether the setup file put this copy here, rather than the
// user from the zip (windows/installer/spytify.nsi).
func installed(dir string) bool {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `Software\Microsoft\Windows\CurrentVersion\Uninstall\Spytify`, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer k.Close()
	at, _, err := k.GetStringValue("InstallLocation")
	return err == nil && strings.EqualFold(filepath.Clean(at), filepath.Clean(dir))
}

// Possible says whether this copy can update itself: a release with a key,
// in a folder of its own that it can write to, or installed.
func Possible() bool {
	dir := appDir()
	if _, err := publicKey(); err != nil || dir == "" {
		return false
	}
	if installed(dir) {
		return true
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
// returns nil, the app must quit: the new one starts, or the setup file
// waits for that.
func Run(ctx context.Context, tag, state string, ready func() error) error {
	dir := appDir()
	if !installed(dir) {
		if err := Standalone(ctx, tag, dir, ready); err != nil {
			return err
		}
		return osopen.Open(filepath.Join(dir, "Spytify.exe"))
	}
	file, sum, err := Fetch(ctx, tag, SetupName(tag), filepath.Join(state, "update"))
	if err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	// /UPDATE waits for the app to close and opens the new one.
	err = osopen.Elevated(file, sum, "/S /UPDATE=1", false)
	if errors.Is(err, windows.ERROR_CANCELLED) {
		return ErrCancelled
	}
	return err
}
