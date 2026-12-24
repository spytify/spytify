package main

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"time"

	"github.com/go-ole/go-ole"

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
	w, err := openWASAPI(o.device)
	if err != nil {
		return nil, err
	}
	session, err := openSession(p.Control)
	if err != nil {
		w.close()
		return nil, fmt.Errorf("media session: %w", err)
	}
	fmt.Printf("fakeplayer: playing to %s, with a media session\n", w.deviceName)
	publish := func(e meta.Event) {
		printEvent(e)
		session.update(e)
	}
	return &winSink{w: w, session: session, delayed: newDelayed(publish)}, nil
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
	s.session.close()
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
