package fake

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
)

// recSink keeps what a player gives, in order.
type recSink struct {
	got    []string
	frames []byte
	// onEvent runs after each event is kept.
	onEvent func(meta.Event)
}

func (r *recSink) Chunk(_ context.Context, c capture.Chunk) error {
	if len(r.got) == 0 || r.got[len(r.got)-1] != "audio" {
		r.got = append(r.got, "audio")
	}
	r.frames = append(r.frames, c.Data...)
	return nil
}

func (r *recSink) Event(_ context.Context, e meta.Event) error {
	var s string
	switch e.Kind {
	case meta.TrackChanged:
		s = strings.TrimSpace("track " + e.Track.Title)
	case meta.StatusChanged:
		s = "status " + string(e.Status)
	default:
		s = fmt.Sprintf("kind %d", e.Kind)
	}
	if e.PositionMs >= 0 {
		s += " @" + time.Duration(e.PositionMs*int64(time.Millisecond)).String()
	}
	r.got = append(r.got, s)
	if r.onEvent != nil {
		r.onEvent(e)
	}
	return nil
}

// A player begun paused 980 ms into its first item says so first, the
// item then its status, as a real one is read when a session begins. It
// plays nothing until it is told to play, then the item from 980 ms on.
func TestAPlayerBegunPausedWaitsToBeToldToPlay(t *testing.T) {
	tl := load(t, "paused-start")
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	sink := &recSink{}
	sink.onEvent = func(e meta.Event) {
		if e.Kind == meta.StatusChanged && e.Status == meta.Paused {
			if len(sink.frames) > 0 {
				t.Error("the player played before it was told to")
			}
			_ = p.Control("play")
		}
	}
	if err := p.Run(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	want := "track Paused Just In @980ms, status Paused @980ms, status Playing, audio, track Next in Line @0s, audio, status Stopped, track, audio"
	if got := strings.Join(sink.got, ", "); got != want {
		t.Errorf("the player gave\n%s\nwant\n%s", got, want)
	}
	f, first, err := tl.ItemAudio(0)
	if err != nil {
		t.Fatal(err)
	}
	from := f.FramesFromMs(980) * int64(f.FrameBytes())
	if rest := first[from:]; !bytes.HasPrefix(sink.frames, rest) {
		t.Error("the player did not go on from 980 ms into its first item")
	}
}

// A start must be within the timeline.
func TestAStartOutsideTheTimelineIsRefused(t *testing.T) {
	for _, st := range []Start{{Item: 2}, {Item: -1}, {AtMs: 8000}, {AtMs: -1}} {
		tl := load(t, "paused-start")
		tl.Start = &st
		if err := tl.validate(); err == nil {
			t.Errorf("start %+v was taken", st)
		}
	}
}
