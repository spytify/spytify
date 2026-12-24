package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
)

// openOutput opens the output device, which the player then plays to
// through WASAPI, and publishes the player's media session, which says what
// it plays and hands it the buttons pressed. What plays is printed too.
func openOutput(o options, p *fake.Player) (output, error) {
	// The player runs on this goroutine: its audio calls stay on this
	// thread, in the multithreaded apartment.
	runtime.LockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		// S_FALSE: the thread already was.
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			return nil, fmt.Errorf("COM: %w", err)
		}
	}
	b, err := loadBehavior(o.timeline)
	if err != nil {
		return nil, err
	}
	if b.AppID != nil {
		// Before the session is made: its app id is the process's.
		id, err := windows.UTF16PtrFromString(*b.AppID)
		if err != nil {
			return nil, err
		}
		if hr, _, _ := procSetAppID.Call(uintptr(unsafe.Pointer(id))); hr != 0 {
			return nil, fmt.Errorf("app id %q: %w", *b.AppID, ole.NewError(hr))
		}
	}
	w, err := openWASAPI(o.device)
	if err != nil {
		return nil, err
	}
	if !b.Session {
		// As a player whose media controls are off (#960, #976).
		fmt.Printf("fakeplayer: playing to %s, with no media session\n", w.deviceName)
		return &winSink{w: w, delayed: newDelayed(printEvent)}, nil
	}
	session, err := openSession(b, p.Control)
	if err != nil {
		w.close()
		return nil, fmt.Errorf("media session: %w", err)
	}
	fmt.Printf("fakeplayer: playing to %s, with a media session: %s\n", w.deviceName, describe(b))
	publish := func(e meta.Event) {
		printEvent(e)
		session.update(e)
	}
	return &winSink{w: w, session: session, delayed: newDelayed(publish)}, nil
}

var procSetAppID = windows.NewLazySystemDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")

// describe says how the session is told, for the output.
func describe(b behavior) string {
	s := fmt.Sprintf("order %s", b.Order)
	if b.Order == orderTimelineFirst {
		s += fmt.Sprintf(" (title %d ms later)", b.TitleAfterMs)
	}
	if b.ReportEveryMs > 0 {
		s += fmt.Sprintf(", a report every %d ms", b.ReportEveryMs)
	}
	for _, f := range []struct {
		n    int64
		what string
	}{{b.ResumeReportAfterMs, "resume told %d ms late"}, {b.StatusLagMs, "status told %d ms late"}, {b.ThumbnailAfterMs, "cover %d ms after the title"}, {b.SessionAfterMs, "published %d ms late"}} {
		if f.n > 0 {
			s += ", " + fmt.Sprintf(f.what, f.n)
		}
	}
	if b.StatusWithReports {
		s += ", status only with the reports"
	}
	if b.RepeatWithReports && b.ReportEveryMs > 0 {
		s += ", a repeat told with the next report"
	}
	if b.Restart == restartEcho {
		s += ", a seek to 0 told and not followed"
	}
	if b.AppID != nil {
		s += fmt.Sprintf(", app id %q", *b.AppID)
	}
	return s
}

type winSink struct {
	*delayed
	w       *wasapiOut
	session *mediaSession
}

func (s *winSink) Chunk(ctx context.Context, c capture.Chunk) error {
	return s.w.write(ctx, c)
}

func (s *winSink) Close() {
	s.w.close()
	s.delayed.close()
	if s.session != nil {
		s.session.close()
	}
}

// printEvent says what the player plays now, as a media session would.
func printEvent(e meta.Event) {
	at := time.Now().Format("15:04:05.000")
	switch e.Kind {
	case meta.TrackChanged:
		if e.Track.Empty() {
			fmt.Printf("%s no track\n", at)
			return
		}
		again := ""
		if e.Restart {
			again = ", from its start again"
		}
		fmt.Printf("%s track %q by %v, %d ms%s\n", at, e.Track.Title, e.Track.Artists, e.Track.LengthMs, again)
	case meta.StatusChanged:
		fmt.Printf("%s %s\n", at, e.Status)
	case meta.Seeked:
		fmt.Printf("%s at %d ms\n", at, e.PositionMs)
	}
}
