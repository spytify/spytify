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
	b, err := fake.LoadBehavior(o.timeline)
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
	out, err := loadOutage(o.timeline)
	if err != nil {
		return nil, err
	}
	w, err := openWASAPI(o.device)
	if err != nil {
		return nil, err
	}
	if out != nil && out.To != "" {
		same, name, err := w.isOutput(out.To)
		if err == nil && !same {
			err = fmt.Errorf("%s is another output than %s: a move goes back to the output played to, the only one nobody hears", name, w.deviceName)
		}
		if err != nil {
			w.close()
			return nil, fmt.Errorf("audio_output: to %q: %w", out.To, err)
		}
	}
	if out != nil {
		fmt.Printf("fakeplayer: %s\n", out)
	}
	if b.NoSession {
		// As a player whose media controls are off (#960, #976).
		fmt.Printf("fakeplayer: playing to %s, with no media session\n", w.deviceName)
		return &winSink{w: w, out: out, mode: out.mode(0), delayed: newDelayed(printEvent)}, nil
	}
	session, err := openSession(b, p.Control)
	if err != nil {
		w.close()
		return nil, fmt.Errorf("media session: %w", err)
	}
	fmt.Printf("fakeplayer: playing to %s, with a media session: %s\n", w.deviceName, fake.Describe(b))
	publish := func(e meta.Event) {
		printEvent(e)
		session.update(e)
	}
	return &winSink{w: w, session: session, out: out, mode: out.mode(0), delayed: newDelayed(publish)}, nil
}

var procSetAppID = windows.NewLazySystemDLL("shell32.dll").NewProc("SetCurrentProcessExplicitAppUserModelID")

type winSink struct {
	*delayed
	w       *wasapiOut
	session *mediaSession

	// out is the timeline's audio_output block, nil without one; played
	// is how much of the timeline's audio has played, and mode what the
	// output does now. streamed says a stream was opened already.
	out      *outage
	played   time.Duration
	mode     outputMode
	streamed bool
	// paused says the session was told paused when the output was lost,
	// once lostAt had played.
	paused bool
	lostAt time.Duration
}

// Chunk plays c, or what the output does with it once lost: nothing, or
// zeros. The player keeps its own time, so a lost output still takes as
// long as the audio would play.
func (s *winSink) Chunk(ctx context.Context, c capture.Chunk) error {
	if s.out == nil {
		return s.w.write(ctx, c)
	}
	fb := int64(c.Format.FrameBytes())
	data := c.Data
	for _, p := range s.out.split(s.played, c.Format, int64(len(data))/fb) {
		if s.turn(p.mode) && p.mode != modeLost {
			// A new stream starts empty, where the player writes outputLead
			// ahead: zeros fill that, so its sound plays when the player
			// says, and the stream does not run dry.
			lead := capture.Chunk{Format: c.Format, Data: make([]byte, c.Format.FramesFromMs(outputLead.Milliseconds())*fb)}
			if err := s.w.write(ctx, lead); err != nil {
				return err
			}
		}
		piece := capture.Chunk{Format: c.Format, Data: data[:p.frames*fb]}
		data = data[p.frames*fb:]
		s.played += framesDuration(c.Format, p.frames)
		switch p.mode {
		case modeLost:
			continue
		case modeZeros:
			piece.Data = make([]byte, len(piece.Data))
		}
		if err := s.w.write(ctx, piece); err != nil {
			return err
		}
		s.streamed = true
	}
	return nil
}

// turn makes the output do m from now, and says so: a lost output drops
// its stream, and the next one opens with the next write. It reports
// whether the output changed.
func (s *winSink) turn(m outputMode) bool {
	if m == s.mode {
		return false
	}
	from := s.mode
	s.mode = m
	at := time.Now().Format("15:04:05.000")
	s.w.dropStream()
	switch m {
	case modeLost:
		fmt.Printf("%s fakeplayer: the output is lost at %d ms of audio: its stream is gone, with what it held\n", at, s.played.Milliseconds())
	case modeZeros:
		fmt.Printf("%s fakeplayer: a stream of zeros opens on %s\n", at, s.w.deviceName)
	case modePlays:
		if !s.streamed {
			fmt.Printf("%s fakeplayer: its first stream opens on %s, at %d ms of audio\n", at, s.w.deviceName, s.played.Milliseconds())
			break
		}
		fmt.Printf("%s fakeplayer: the output is back: a stream opens on %s\n", at, s.w.deviceName)
	}
	if s.session == nil || s.out.SessionSays != "paused" {
		return true
	}
	// The status told while lost; the position is where the player is.
	switch {
	case m == modeLost:
		s.paused, s.lostAt = true, s.played
		s.session.update(meta.Event{Kind: meta.StatusChanged, Status: meta.Paused, PositionMs: -1})
		fmt.Printf("%s   session told: Paused\n", at)
	case from == modeLost && s.paused:
		// The player played on while lost.
		s.paused = false
		s.session.playAgain(s.played - s.lostAt)
		fmt.Printf("%s   session told: Playing\n", at)
	}
	return true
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
