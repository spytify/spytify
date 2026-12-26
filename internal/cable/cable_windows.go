package cable

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/spytify/spytify/internal/osopen"
	"github.com/spytify/spytify/internal/proc"
)

const (
	outputs = `SOFTWARE\Microsoft\Windows\CurrentVersion\MMDevices\Audio\Render`
	// driverName is the name of the driver behind an output.
	driverName = "{b3f8fa53-0004-438e-9003-51a46e139bfc},6"
	driver     = "VB-Audio Virtual Cable"
	active     = 1
)

// setupSum is the SHA-256 of VB-CABLE's setup in this build, set by
// scripts/build-windows.sh; empty when the build has none.
var setupSum string

// installed says whether Windows has an active VB-CABLE output, the one the
// recorder looks for.
func installed() bool {
	root, err := registry.OpenKey(registry.LOCAL_MACHINE, outputs, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer root.Close()
	ids, _ := root.ReadSubKeyNames(-1)
	for _, id := range ids {
		if isCable(root, id) {
			return true
		}
	}
	return false
}

func isCable(root registry.Key, id string) bool {
	out, err := registry.OpenKey(root, id, registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer out.Close()
	if state, _, err := out.GetIntegerValue("DeviceState"); err != nil || state != active {
		return false
	}
	props, err := registry.OpenKey(out, "Properties", registry.READ|registry.WOW64_64KEY)
	if err != nil {
		return false
	}
	defer props.Close()
	name, _, err := props.GetStringValue(driverName)
	return err == nil && name == driver
}

func beside(name string) string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Join(filepath.Dir(exe), name)
}

func setup() string { return beside(filepath.Join("vbcable", "VBCABLE_Setup_x64.exe")) }

// Offered says whether VB-CABLE is missing and this build can install it.
func Offered() bool {
	if setupSum == "" || installed() {
		return false
	}
	_, err := os.Stat(setup())
	return err == nil
}

// Install runs VB-CABLE's setup and waits for its output. It blocks while
// Windows asks the user.
func Install() error {
	// Windows makes a new sound device the default one: the user's own come
	// back right after.
	keep := func(string) {}
	if f, err := os.CreateTemp("", "spytify-defaults-*"); err == nil {
		f.Close()
		defer os.Remove(f.Name())
		keep = func(flag string) { _ = proc.Command(beside("spytify-tap.exe"), flag, f.Name()).Run() }
	}
	keep("--save-defaults")
	// -i installs, -h hides VB-CABLE's own window.
	err := osopen.Elevated(setup(), setupSum, "-i -h", true)
	switch {
	case errors.Is(err, windows.ERROR_CANCELLED):
		return ErrCancelled
	case errors.Is(err, osopen.ErrChanged):
		return errors.New("VB-CABLE's setup is not the one Spytify came with: download Spytify again")
	}
	if err != nil {
		return fmt.Errorf("VB-CABLE's setup: %w", err)
	}
	seen := false
	for end := time.Now().Add(10 * time.Second); !seen && time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
		seen = installed()
	}
	keep("--restore-defaults")
	if !seen {
		return ErrNotSeen
	}
	return nil
}
