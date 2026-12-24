package core

import (
	"context"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

// A session raises a player turned down to 100% before its watch begins
// (#755). The watch reports the volume it finds, as on Windows the Volume
// Mixer slider the capture helper gives: that is then the session's own
// 100%, not the 40% it replaced, so no low volume is said. The player gets
// its 40% back once the session ends.
func TestTheVolumeIsRaisedBeforeTheWatchBegins(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	c, rec := newTestCore(t, true)
	b := c.backends.(fakeBackends).b
	_ = b.SetVolume(0.4)
	c.backends = volumeWatchBackends{b}
	if _, err := c.StartSession(SessionOptions{}); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(20 * time.Second)
	for idle(rec.all()) < 1 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	c.Wait()
	for _, ev := range rec.all() {
		var e proto.ErrorEvent
		if ev.Method == proto.EventError && ev.Decode(&e) == nil && e.Code == proto.ErrorPlayerVolumeLow && e.Volume != nil {
			t.Fatalf("the session said the player was at %d%%: its watch began before the volume was raised", *e.Volume)
		}
	}
	if v, _ := b.Volume(); v != 0.4 {
		t.Fatalf("volume %.2f after the session, want its 0.40 back", v)
	}
}

// volumeWatchBackends is the fake player, whose watch also reports the
// player's volume as it finds it when the watch begins.
type volumeWatchBackends struct{ b *fake.Backend }

func (f volumeWatchBackends) New(target.Target) (capture.Capture, meta.NowPlaying, error) {
	return f.b, volumeWatch{f.b}, nil
}

func (f volumeWatchBackends) Probe(target.Target) []proto.Check { return nil }

type volumeWatch struct{ *fake.Backend }

// Watch reports the volume it finds after the current state's first two
// events, a TrackChanged then a StatusChanged.
func (w volumeWatch) Watch(ctx context.Context, t target.Target) (<-chan meta.Event, error) {
	v, err := w.Volume()
	if err != nil {
		return nil, err
	}
	events, err := w.Backend.Watch(ctx, t)
	if err != nil {
		return nil, err
	}
	out := make(chan meta.Event)
	go func() {
		defer close(out)
		// The fake player's events are drained once the session no
		// longer reads them.
		defer func() {
			go func() {
				for range events {
				}
			}()
		}()
		send := func(e meta.Event) bool {
			select {
			case out <- e:
				return true
			case <-ctx.Done():
				return false
			}
		}
		n := 0
		for e := range events {
			if !send(e) {
				return
			}
			if n++; n == 2 && !send(meta.Event{Kind: meta.VolumeChanged, Volume: v}) {
				return
			}
		}
	}()
	return out, nil
}
