// Command spytify-ui is the desktop client of spytifyd: a window, a tray
// menu, and nothing that records by itself. It starts the daemon when it
// is not running and a player is configured.
package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2/app"

	"github.com/spytify/spytify/internal/crash"
	"github.com/spytify/spytify/internal/dllsearch"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/telemetry"
	"github.com/spytify/spytify/internal/ui"
	"github.com/spytify/spytify/internal/ui/instance"
	"github.com/spytify/spytify/internal/ui/link"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/internal/ui/opengl"
	"github.com/spytify/spytify/internal/update"
)

func main() {
	// Before GLFW and Fyne load any DLL by name. Should Windows refuse,
	// the app runs as it did.
	_ = dllsearch.System32Only()
	target.LoadDotEnv()
	env := target.Load()

	// Fyne draws with OpenGL. Without a graphics driver offering it, the
	// app on Windows draws with Mesa's, in software: in this process when
	// no driver is listed, else in a copy of itself started to load it
	// first, should the driver offer no pixel format GLFW takes. Elsewhere,
	// or without Mesa either, it says why it has no window.
	software := opengl.Software()
	var noGL error
	switch {
	case software:
		noGL = opengl.UseSoftware()
	case opengl.NoDriverListed() && opengl.UseSoftware() == nil:
		software = true
	}
	if noGL == nil {
		noGL = opengl.Check()
	}
	if noGL != nil && !software && opengl.StartSoftware() == nil {
		return
	}

	// Opened again while it runs, Spytify shows the window it has, hidden
	// to the tray or not, rather than starting a second app. Should the
	// socket fail, the app runs all the same.
	socket := strings.TrimSuffix(env.SocketPath, ".sock") + "-ui.sock"
	inst, err := instance.Claim(socket)
	// After an update, the version it replaced may still be closing.
	if dir := folder(); update.Pending(dir) {
		for end := time.Now().Add(20 * time.Second); errors.Is(err, instance.ErrRunning) && time.Now().Before(end); {
			time.Sleep(200 * time.Millisecond)
			inst, err = instance.Claim(socket)
		}
		go cleanUpdate(dir)
	}
	if errors.Is(err, instance.ErrRunning) {
		return
	}

	// A crash of the app leaves its trace for the next launch to send,
	// with the lines the runtime prints to stderr only.
	crashLog := filepath.Join(env.StateDir, "spytify-ui.crash.log")
	crash.Keep(crashLog)
	crash.CaptureStderr(crashLog)

	fa := app.NewWithID("org.spytify.ui")
	fa.SetIcon(ui.Logo)
	m := model.New()
	// It says too how big the app and the computer's memory were a minute
	// before at most, and how long the app's lists had grown.
	crash.Vitals(crashLog, func() map[string]string {
		rows, logs, cleared := m.Sizes()
		return map[string]string{"ui.rows": strconv.Itoa(rows), "ui.logs": strconv.Itoa(logs), "ui.cleared": strconv.Itoa(cleared)}
	})
	l := link.New(env.SocketPath, m)
	tel := telemetry.New(telemetry.Options{Prefs: fa.Preferences()})
	// At quit, what is queued leaves within 2 s or is dropped.
	defer tel.Close()
	saved := savedSettings(env.ConfigPath)
	privacy := map[string]any{settings.PrivacyBugTracker.String(): saved.Bool(settings.PrivacyBugTracker)}
	// Fyne would close the app, or keep it running with no window, without
	// a word: say why instead, and leave the recorder alone.
	if noGL != nil {
		ui.NoWindow(fa, tel, privacy, noGL)
		return
	}
	// With a player to record, the app starts spytifyd itself; with none,
	// it asks for one first.
	auto := len(env.Target.ProcessNames) > 0
	w := ui.New(fa, l, m, ui.Options{StateDir: env.StateDir, CoverCache: ui.DefaultCoverCache(), Socket: env.SocketPath, AutoStart: auto,
		Telemetry: tel, Privacy: privacy, SoftwareOpenGL: software})
	if inst != nil {
		defer inst.Close()
		go inst.Serve(w.Reopen)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go l.Run(ctx)
	go func() {
		// Give an already running daemon a moment to answer first.
		time.Sleep(800 * time.Millisecond)
		if m.Snapshot().Conn != model.Connected && auto {
			w.StartDaemon()
		}
	}()
	w.ShowAndRun()
}

// folder is the one the app runs from.
func folder() string {
	exe, err := os.Executable()
	if err != nil {
		return ""
	}
	return filepath.Dir(exe)
}

// cleanUpdate removes the version an update replaced, once its last program
// closed.
func cleanUpdate(dir string) {
	for range 30 {
		if update.Clean(dir) == nil {
			return
		}
		time.Sleep(time.Second)
	}
}

// savedSettings are the settings of config.toml, which the app needs
// before the recorder answers, or when it does not.
func savedSettings(path string) settings.Values {
	if store, err := settings.Open(path); err == nil {
		return store.Values()
	}
	return settings.Defaults()
}
