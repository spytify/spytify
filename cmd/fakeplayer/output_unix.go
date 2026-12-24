//go:build !windows

package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/pcm"
)

// openOutput puts the player on the session bus at once, stopped, so a
// recorder finds it during the start delay; it plays through pw-play.
func openOutput(o options, p *fake.Player) (output, error) {
	conn, err := dbus.ConnectSessionBus()
	if err != nil {
		return nil, fmt.Errorf("session bus: %w", err)
	}
	srv, err := fake.ServeMPRIS(conn, o.name, p)
	if err != nil {
		conn.Close()
		return nil, err
	}
	return &pwSink{name: o.name, conn: conn, delayed: newDelayed(srv.Update)}, nil
}

// pwSink plays chunks through pw-play, one process per stream format, so a
// format change recreates the stream as a real player does.
type pwSink struct {
	*delayed
	name   string
	conn   *dbus.Conn
	format pcm.Format
	cmd    *exec.Cmd
	stdin  io.WriteCloser
}

func (s *pwSink) Chunk(ctx context.Context, c capture.Chunk) error {
	if s.cmd == nil || c.Format != s.format {
		s.closeStream()
		if err := s.open(c.Format); err != nil {
			return err
		}
	}
	_, err := s.stdin.Write(c.Data)
	return err
}

func (s *pwSink) Close() {
	s.closeStream()
	s.delayed.close()
	// Stay on the bus a moment so the recorder sees the final state.
	time.Sleep(500 * time.Millisecond)
	s.conn.Close()
}

func (s *pwSink) open(f pcm.Format) error {
	format := "s16"
	if f.Sample == pcm.F32LE {
		format = "f32"
	}
	cmd := exec.Command("pw-play",
		"--raw",
		"--rate", strconv.Itoa(f.Rate),
		"--channels", strconv.Itoa(f.Channels),
		"--format", format,
		"--latency", "100ms",
		"-P", fmt.Sprintf("{ application.name = %q media.name = %q }", s.name, s.name),
		"-")
	cmd.Stderr = os.Stderr
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("pw-play: %w", err)
	}
	s.cmd, s.stdin, s.format = cmd, stdin, f
	return nil
}

func (s *pwSink) closeStream() {
	if s.cmd == nil {
		return
	}
	s.stdin.Close()
	_ = s.cmd.Wait()
	s.cmd, s.stdin = nil, nil
}
