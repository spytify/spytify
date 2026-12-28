package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spytify/spytify/internal/pcm"
)

// What the output does after it is lost.
const (
	thenStop    = "stop"
	thenSilence = "silence"
	thenMove    = "move"
)

// outage is a timeline's "audio_output" block: the player plays with no
// output for a while, as with a headset that is unplugged (#802). The
// player goes on: its timeline runs, and its media session says it plays,
// unless session_says is "paused". Times are of the timeline's audio,
// lead-in included.
//
// Before no_stream_until_ms, the player opens no stream: it has no audio
// session at all, as the player had none at Record in #802, and its audio
// goes nowhere. At lost_at_ms, the stream goes, with what it held
// unplayed. Then:
//   - stop: no stream again, the audio goes nowhere;
//   - silence: after gap_ms, a stream that plays zeros;
//   - move: after gap_ms, a stream that plays the audio again, on the
//     output that to names, which can only be the one played to: it is
//     the only output nobody hears on the test computers.
//
// This is the player's own stream, closed and opened again: Windows does
// not tell that a device went away, the default output stays as it is,
// and no endpoint comes back with a new id. Its audio session also stays
// listed, inactive, where a device that goes away takes it.
type outage struct {
	NoStreamUntilMs int64  `json:"no_stream_until_ms"`
	LostAtMs        int64  `json:"lost_at_ms"`
	Then            string `json:"then"`
	GapMs           int64  `json:"gap_ms"`
	To              string `json:"to"`
	SessionSays     string `json:"session_says"`
}

// loadOutage reads the "audio_output" block of the timeline at path; nil
// when it has none.
func loadOutage(path string) (*outage, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tl struct {
		AudioOutput json.RawMessage `json:"audio_output"`
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if tl.AudioOutput == nil {
		return nil, nil
	}
	o := &outage{}
	dec := json.NewDecoder(bytes.NewReader(tl.AudioOutput))
	dec.DisallowUnknownFields()
	if err := dec.Decode(o); err != nil {
		return nil, fmt.Errorf("%s: audio_output: %w", path, err)
	}
	if err := o.check(); err != nil {
		return nil, fmt.Errorf("%s: audio_output: %w", path, err)
	}
	return o, nil
}

func (o *outage) check() error {
	switch {
	case o.NoStreamUntilMs < 0:
		return fmt.Errorf("no_stream_until_ms is negative")
	case o.LostAtMs < 0:
		return fmt.Errorf("lost_at_ms is negative")
	case o.NoStreamUntilMs == 0 && o.LostAtMs == 0:
		return fmt.Errorf("it needs no_stream_until_ms or lost_at_ms above 0")
	case o.LostAtMs == 0:
		if o.Then != "" || o.GapMs != 0 || o.To != "" || o.SessionSays != "" {
			return fmt.Errorf("then, gap_ms, to and session_says are for lost_at_ms")
		}
		return nil
	case o.LostAtMs <= o.NoStreamUntilMs:
		return fmt.Errorf("lost_at_ms must come after no_stream_until_ms")
	}
	if o.Then == "" {
		o.Then = thenStop
	}
	switch {
	case !slices.Contains([]string{thenStop, thenSilence, thenMove}, o.Then):
		return fmt.Errorf("then %q is none of stop, silence, move", o.Then)
	case o.GapMs < 0:
		return fmt.Errorf("gap_ms is negative")
	case o.Then == thenStop && o.GapMs != 0:
		return fmt.Errorf("gap_ms is for silence and move: a stopped output does not come back")
	case o.Then == thenMove && o.GapMs == 0:
		// A move is a stream closed then another opened: it takes time.
		return fmt.Errorf("a move needs gap_ms above 0")
	case o.Then != thenMove && o.To != "":
		return fmt.Errorf("to is for move")
	case !slices.Contains([]string{"", "playing", "paused"}, o.SessionSays):
		return fmt.Errorf("session_says %q is neither playing nor paused", o.SessionSays)
	}
	return nil
}

// String says what the output does, for the fake's first line.
func (o *outage) String() string {
	var says []string
	if o.NoStreamUntilMs > 0 {
		says = append(says, fmt.Sprintf("no stream until %d ms of audio", o.NoStreamUntilMs))
	}
	if o.LostAtMs > 0 {
		says = append(says, o.lost())
	}
	return strings.Join(says, "; ")
}

// lost says what lost_at_ms and its fields do.
func (o *outage) lost() string {
	s := fmt.Sprintf("its output lost at %d ms of audio", o.LostAtMs)
	switch o.Then {
	case thenStop:
		s += ", for good"
	case thenSilence:
		s += fmt.Sprintf(", then a stream of zeros %d ms after", o.GapMs)
	case thenMove:
		s += fmt.Sprintf(", then back %d ms after", o.GapMs)
	}
	if o.SessionSays == "paused" {
		s += ", its media session saying paused while lost"
	}
	return s
}

// outputMode is what the output does with a stretch of the audio.
type outputMode int

const (
	modePlays outputMode = iota // a stream plays the audio
	modeLost                    // no stream: the audio goes nowhere
	modeZeros                   // a stream plays zeros
)

// mode is what the output does once played of the timeline's audio has
// played; a nil outage plays it all.
func (o *outage) mode(played time.Duration) outputMode {
	switch {
	case o == nil:
		return modePlays
	case played < ms(o.NoStreamUntilMs):
		return modeLost
	case o.LostAtMs == 0 || played < ms(o.LostAtMs):
		return modePlays
	case o.Then == thenStop || played < ms(o.LostAtMs+o.GapMs):
		return modeLost
	case o.Then == thenSilence:
		return modeZeros
	}
	return modePlays
}

// part is a stretch of a chunk, in frames, and what the output does with
// it.
type part struct {
	frames int64
	mode   outputMode
}

// split cuts a chunk of frames in f, which begins once played of the
// timeline's audio has played, where the output's mode changes: at the
// frame that holds the change.
func (o *outage) split(played time.Duration, f pcm.Format, frames int64) []part {
	var parts []part
	for at := int64(0); at < frames; {
		start := played + framesDuration(f, at)
		end := frames
		if o != nil {
			for _, edge := range []time.Duration{ms(o.NoStreamUntilMs), ms(o.LostAtMs), ms(o.LostAtMs + o.GapMs)} {
				if edge > start {
					if n := framesUntil(f, edge-played); n > at && n < end {
						end = n
					}
				}
			}
		}
		m := o.mode(start)
		if k := len(parts); k > 0 && parts[k-1].mode == m {
			parts[k-1].frames += end - at
		} else {
			parts = append(parts, part{frames: end - at, mode: m})
		}
		at = end
	}
	return parts
}

// framesDuration is how long n frames of f play.
func framesDuration(f pcm.Format, n int64) time.Duration {
	return time.Duration(n) * time.Second / time.Duration(f.Rate)
}

// framesUntil is the first frame of f that plays at d or after.
func framesUntil(f pcm.Format, d time.Duration) int64 {
	return int64((d*time.Duration(f.Rate) + time.Second - 1) / time.Second)
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }
