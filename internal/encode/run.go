package encode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/pkg/proto"
)

// stallAfter is how long ffmpeg may go without moving through the audio
// before it is taken for stuck and stopped. A run that moves has no limit:
// a long track on a slow computer takes the time it takes (#956).
var stallAfter = proto.EncodeStallS * time.Second

// ErrStalled means ffmpeg stopped moving through the audio and was stopped.
var ErrStalled = errors.New("ffmpeg made no progress")

// progress reads ffmpeg's -progress output and notes where it is in the
// audio, and when that last moved.
type progress struct {
	mu   sync.Mutex
	buf  []byte
	at   string
	done time.Duration
	last time.Time
}

func (p *progress) Write(b []byte) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.buf = append(p.buf, b...)
	for {
		i := bytes.IndexByte(p.buf, '\n')
		if i < 0 {
			break
		}
		line := strings.TrimSpace(string(p.buf[:i]))
		p.buf = p.buf[i+1:]
		if v, ok := strings.CutPrefix(line, "out_time_us="); ok && v != p.at {
			p.at, p.last = v, time.Now()
			// N/A until ffmpeg wrote some audio.
			if us, err := strconv.ParseInt(v, 10, 64); err == nil && us >= 0 {
				p.done = time.Duration(us) * time.Microsecond
			}
		}
	}
	return len(b), nil
}

// where is how far ffmpeg went in the audio, and how long ago that moved.
func (p *progress) where() (done, idle time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.done, time.Since(p.last)
}

// run runs ffmpeg and returns its error output, and a *RunError named what
// when it fails. It is stopped once it made no progress for stallAfter, or
// f.StallAfter when set. report, when set, is told where it is as it
// starts, then every progressEvery; never once run returned.
func (f *FFmpeg) run(ctx context.Context, what string, args []string, report func(Progress)) (string, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stall := stallAfter
	if f.StallAfter > 0 {
		stall = f.StallAfter
	}
	p := &progress{last: time.Now()}
	cmd := proc.CommandContext(ctx, f.Path, append([]string{"-progress", "pipe:1", "-nostats"}, args...)...)
	var stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = p, &stderr
	cmd.WaitDelay = 5 * time.Second
	if err := cmd.Start(); err != nil {
		return "", runError(what, err, "")
	}
	every := stall / 4
	if report != nil {
		report(Progress{})
		every = min(every, progressEvery)
	}
	done := make(chan struct{})
	watched := make(chan struct{})
	var stuck atomic.Bool
	go func() {
		defer close(watched)
		tick := time.NewTicker(every)
		defer tick.Stop()
		for {
			select {
			case <-done:
				return
			case <-tick.C:
				at, idle := p.where()
				if idle >= stall {
					stuck.Store(true)
					cancel()
					return
				}
				if report != nil {
					report(Progress{Done: at, Idle: idle})
				}
			}
		}
	}()
	err := cmd.Wait()
	close(done)
	<-watched
	out := stderr.String()
	// A run that ended on its own as the watchdog fired is not a stall.
	if err != nil && stuck.Load() {
		return out, runError(what, fmt.Errorf("%w for %v, stopped", ErrStalled, stall), out)
	}
	if err != nil {
		return out, runError(what, err, out)
	}
	return out, nil
}

// RunError is an ffmpeg run that failed. Its text keeps the end of what
// ffmpeg wrote; Head keeps the start, where ffmpeg names the first thing
// that went wrong, which a long output pushes out of the text (#936).
type RunError struct {
	msg string
	err error
	// Head is ffmpeg's first lines, paths and all, as the text holds them.
	Head string
}

func (e *RunError) Error() string { return e.msg }

func (e *RunError) Unwrap() error { return e.err }

// runError's text is what, the cause, then the end of ffmpeg's stderr when
// it wrote something: an ffmpeg that did not start, or was stopped before
// it wrote, ends the text with the cause (#1103).
func runError(what string, err error, stderr string) *RunError {
	msg := fmt.Sprintf("%s: %v", what, err)
	if t := tail(stderr); t != "" {
		msg += ": " + t
	}
	return &RunError{msg: msg, err: err, Head: head(stderr)}
}

func num(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

// Heads keep at most headLines lines and headBytes bytes.
const (
	headLines = 5
	headBytes = 600
)

// head is the first lines of s, as tail is its end.
func head(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	lines := strings.SplitN(s, "\n", headLines+1)
	if len(lines) > headLines {
		s = strings.Join(lines[:headLines], "\n") + "\n..."
	}
	if len(s) > headBytes {
		s = strings.ToValidUTF8(s[:headBytes], "") + "..."
	}
	return s
}

// tail is the last 600 bytes of s, with CRLF made LF and cut between
// characters, as head does: ffmpeg names the files, whose names often
// have accents (#1104).
func tail(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n"))
	if len(s) > 600 {
		return "..." + strings.ToValidUTF8(s[len(s)-600:], "")
	}
	return s
}
