package meta

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// JXA reads now-playing from the player's AppleScript dictionary on macOS.
// Players that are scriptable expose the same vocabulary: current track,
// player state, player position, next track, pause, sound volume. The
// player is named by its bundle id (or process name), never in code.
type JXA struct {
	Interval time.Duration
	// Logf receives scripting errors, once per distinct message.
	Logf func(format string, args ...any)

	mu   sync.Mutex
	spec string
	unit string
	ask  restartAsk
}

// NewJXA returns a backend polling every 250 ms.
func NewJXA() *JXA { return &JXA{Interval: 250 * time.Millisecond} }

// Target sets the player for Control and Volume without watching it.
func (j *JXA) Target(t target.Target) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.spec, j.unit = t.AppSpecifier(), t.DurationUnit
}

func (j *JXA) specifier() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.spec
}

// explain turns a scripting error into what the user can do about it.
func explain(err string) string {
	if strings.Contains(err, "-1743") || strings.Contains(err, "Not authorized") || strings.Contains(err, "not allowed") {
		return "macOS does not let spytify read the player: allow it in System Settings > Privacy & Security > Automation (" + err + ")"
	}
	return "the player's AppleScript interface failed: " + err
}

// Watch starts the poller and reports changes.
func (j *JXA) Watch(ctx context.Context, t target.Target) (<-chan Event, error) {
	j.Target(t)
	spec := j.specifier()
	if spec == "" {
		return nil, ErrNoPlayer
	}
	interval := j.Interval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	cmd := proc.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", pollScript, spec, strconv.FormatFloat(interval.Seconds(), 'f', 3, 64))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("osascript: %w", err)
	}
	out := make(chan Event, 64)
	tracker := &pollTracker{unit: t.DurationUnit, ask: &j.ask}
	go func() {
		defer cmd.Wait()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<16), 1<<20)
		lastErr := ""
		for sc.Scan() {
			var p playerPoll
			if json.Unmarshal(sc.Bytes(), &p) != nil {
				continue
			}
			p.at = time.Now()
			if p.Error != lastErr {
				lastErr = p.Error
				if p.Error != "" && j.Logf != nil {
					j.Logf("now playing: %s", explain(p.Error))
				}
			}
			for _, e := range tracker.next(p) {
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (j *JXA) run(args ...string) (string, error) {
	spec := j.specifier()
	if spec == "" {
		return "", ErrNoPlayer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmdArgs := append([]string{"-l", "JavaScript", "-e", controlScript, spec}, args...)
	b, err := proc.CommandContext(ctx, "/usr/bin/osascript", cmdArgs...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(b))
		if strings.Contains(msg, "not running") || strings.Contains(msg, "(-2700)") || strings.Contains(msg, "can't be found") {
			return "", ErrNoPlayer
		}
		if strings.Contains(msg, "-1743") || strings.Contains(msg, "Not authorized") {
			return "", errors.New("macOS refused to let spytify control the player: allow it in System Settings > Privacy & Security > Automation")
		}
		return "", fmt.Errorf("%w: %s", ErrUnsupported, msg)
	}
	return strings.TrimSpace(string(b)), nil
}

// Control sends a transport command through the player's dictionary.
func (j *JXA) Control(cmd proto.PlayerCmd) error {
	method := map[proto.PlayerCmd]string{proto.CmdPlay: "play", proto.CmdPause: "pause", proto.CmdNext: "nextTrack", proto.CmdPrevious: "previousTrack", proto.CmdRestart: "restart"}[cmd]
	if method == "" {
		return ErrUnsupported
	}
	if cmd != proto.CmdRestart {
		_, err := j.run(method)
		return err
	}
	// Armed first: a poll may see the restart before the script returns.
	j.ask.arm(time.Now())
	out, err := j.run(method)
	if err == nil {
		err = restarted(out)
	}
	if err != nil {
		j.ask.disarm()
	}
	return err
}

// restarted reads where the restart script left the player, in seconds.
func restarted(out string) error {
	at, err := strconv.ParseFloat(out, 64)
	if err != nil || at < 3 {
		return nil
	}
	s := int(at)
	return fmt.Errorf("the player did not go back to the start of the track: it plays at %d:%02d", s/60, s%60)
}

// Volume is the player's sound volume, from 0 to 1. A player with no item
// loaded has none to tell: it is ErrUnsupported then.
func (j *JXA) Volume() (float64, error) {
	s, err := j.run("volume")
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, ErrUnsupported
	}
	return v / 100, nil
}

func (j *JXA) SetVolume(v float64) error {
	_, err := j.run("setvolume", strconv.Itoa(int(math.Round(v*100))))
	return err
}
