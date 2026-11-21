package ui

import (
	"context"
	"errors"
	"os"
	"runtime"
	"time"

	"fyne.io/fyne/v2"

	"github.com/spytify/spytify/internal/service"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/link"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// stopDaemon shuts spytifyd down as the app quits, unless it runs as a
// login service (spytify-cli service install), which keeps it alive. It
// goes once the takes on their way to their files are saved, or at once,
// those takes stopped, after Stop it and quit.
func (a *App) stopDaemon() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if daemonIsService() {
		// It goes on without the app: the takes the user gave up go all
		// the same.
		if a.stopEncodes {
			for _, r := range encodingRows(a.last) {
				_ = a.link.Do(ctx, proto.MethodTrackStopEncode, proto.TrackStopEncodeParams{ID: r.ID}, nil)
			}
		}
		return
	}
	if a.link.Do(ctx, proto.MethodCoreShutdown, proto.CoreShutdownParams{StopEncodes: a.stopEncodes}, nil) == nil {
		// It answers at once and finishes saving after: let it outlive
		// the app. One that did not answer ends with the app.
		_ = a.link.Release()
	}
}

// daemonIsService reports whether spytifyd is installed as a login
// service; tests replace it.
var daemonIsService = func() bool {
	daemon, err := link.FindDaemon()
	if err != nil {
		return false
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return false
	}
	p, err := service.For(runtime.GOOS, daemon, home, os.Getuid())
	return err == nil && service.Installed(p)
}

// StartDaemon starts spytifyd and reports why when it stops at once.
func (a *App) StartDaemon() {
	fyne.Do(func() {
		a.starting, a.startErr = true, ""
		a.tel.Breadcrumb("app", "starting the recorder", nil)
		if a.launch.started.IsZero() {
			a.launch.started = time.Now()
		}
		a.render()
	})
	go func() {
		err := a.link.StartDaemon()
		if err == nil {
			// Started: it answers in a moment, or this says it did not.
			time.Sleep(startAnswerTimeout)
			err = errNoAnswer
			if a.m.Snapshot().Conn == model.Connected {
				return
			}
		}
		fyne.Do(func() { a.startFailed(err) })
	}()
}

// startAnswerTimeout is how long a started spytifyd has to answer.
const startAnswerTimeout = 15 * time.Second

// errNoAnswer is a spytifyd started that did not answer in time. The
// launch's telemetry counts it by the error, not by its words.
var errNoAnswer = errors.New(lang.RecorderNoAnswer)

// startFailed shows the offline screen with why the recorder did not start,
// then reports it: the report's picture of the window is that screen, and
// it is taken off the toolkit's goroutine once the drawing is done.
func (a *App) startFailed(err error) {
	a.starting, a.startErr = false, err.Error()
	a.render()
	a.launchFailed(err)
}
