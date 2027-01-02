// Package capture records the PCM a single process sends to the OS mixer.
package capture

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/target"
)

// Chunk is a run of interleaved frames. A chunk whose Format differs from
// the previous one marks a stream the player recreated in another format;
// the session never lets such a change land inside one file.
type Chunk struct {
	Data   []byte
	Format pcm.Format
}

// queuedChunks is how many chunks, 10 ms each, wait for a session that
// falls behind before the next ones are dropped (Overruns): 15 s of audio,
// about 5.8 MB at 48 kHz stereo float, held only while it is behind. The
// session writes the take on the goroutine that reads them, so a disk that
// stalls (a drive waking up, an antivirus scanning, a VPN holding writes)
// stalls the reader; 256 chunks, 2.56 s, made such a stall a partial take
// (#838).
const queuedChunks = 1500

// Capture is one OS capture backend.
type Capture interface {
	// Open finds the target's audio stream and starts delivering frames.
	Open(ctx context.Context, t target.Target) (pcm.Format, error)
	// Frames delivers chunks until the stream ends or Close is called;
	// the channel is then closed.
	Frames() <-chan Chunk
	// Overruns counts chunks dropped because the session fell behind.
	Overruns() int64
	Close() error
}

// Healther is a capture that says what it knows of itself, for the report
// of a capture that delivers nothing: facts as strings, under keys that
// start with "capture.", without a device's name or a path. Health is
// safe from any goroutine.
type Healther interface {
	Health() map[string]string
}

// Output is the output device the player plays to, as the capture found
// it: its name, which the user chose, and its mix rate in Hz. Default is set
// when the player had no audio session yet: the output is the system's
// default one, where it most likely plays. Kind and Bus, which the Windows
// and macOS helpers say, are what it is and how it is connected, as
// proto.PlayerOutput has them. Channels, which the Windows helper says, is
// how many channels the output mixes, 0 when not said: the helper records
// in mono from an output of one, else in stereo. Endpoint, which the
// Windows helper says, is the output's endpoint id, "" when not said.
// The zero Output is one not known.
type Output struct {
	Name     string
	Rate     int
	Default  bool
	Kind     string
	Bus      string
	Channels int
	Endpoint string
}

// Outputter is a capture that says the output device the player plays to
// each time it learns it, the helpers of Windows and macOS: when a
// recording starts, and again when the player moves to another output or
// its rate changes. A value not taken yet gives way to the next one.
type Outputter interface {
	Outputs() <-chan Output
}

var (
	ErrUnsupported = errors.New("capture is not available on this platform in the alpha")
	ErrNoStream    = errors.New("the target process has no audio stream yet")
)

func sleep(ctx context.Context, d time.Duration) {
	select {
	case <-ctx.Done():
	case <-time.After(d):
	}
}

// stderrLines and stderrBytes bound what a capture program's stderr adds to
// its health: its last lines, the newest kept when they are too long.
const (
	stderrLines = 5
	stderrBytes = 1000
)

// lineRing keeps the last lines a capture program wrote to stderr. It is
// written line by line or as an io.Writer, and read from any goroutine.
type lineRing struct {
	mu    sync.Mutex
	lines []string
	part  []byte
}

func (r *lineRing) add(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.push(line)
}

func (r *lineRing) push(line string) {
	line = strings.TrimRight(line, "\r")
	if len(line) > stderrBytes {
		line = line[len(line)-stderrBytes:]
	}
	r.lines = append(r.lines, line)
	if len(r.lines) > stderrLines {
		r.lines = r.lines[len(r.lines)-stderrLines:]
	}
}

func (r *lineRing) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.part = append(r.part, p...)
	for {
		i := bytes.IndexByte(r.part, '\n')
		if i < 0 {
			break
		}
		r.push(string(r.part[:i]))
		r.part = r.part[i+1:]
	}
	if len(r.part) > stderrBytes {
		r.part = r.part[len(r.part)-stderrBytes:]
	}
	return len(p), nil
}

// String is the lines kept, oldest first, joined with newlines.
func (r *lineRing) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := strings.Join(r.lines, "\n")
	if len(s) > stderrBytes {
		s = strings.ToValidUTF8(s[len(s)-stderrBytes:], "")
	}
	return s
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
