package core

import (
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// The window's card says the format the recorder captures the track
// playing in, from what the recorder tells its clients, when the stream is
// made again in another format after the track started (#1120): the player
// moved to another output, a call took the headset, or the first audio
// came in another format than the one guessed. A take cut short by the
// change is skipped as incomplete, the track playing on: the card says the
// new format beside it, not the one of the take that ended.
func TestTheCardSaysTheFormatCapturedNow(t *testing.T) {
	mono := pcm.Format{Rate: 44100, Channels: 1, Sample: pcm.S16LE}
	f48 := pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.S16LE}
	call := pcm.Format{Rate: 16000, Channels: 1, Sample: pcm.S16LE}
	a := info("/x/a", "A", 60000)
	// toStereo is #1120: a take starts on an output of one channel at
	// 44.1 kHz, and 5 s in the player moves to one of two channels at
	// 48 kHz. The take ends there, too short to keep, and the rest of the
	// track is not recorded.
	toStereo := func(r *rig) {
		r.setFormat(mono)
		r.quiet(300)
		r.status(meta.Playing)
		r.track(a, 0)
		r.quiet(500)
		r.sound(1, 5000)
		r.setFormat(f48)
		r.sound(1, 4000)
	}
	for _, c := range []struct {
		name   string
		script func(r *rig)
		// skipped is a take the change ended, which the finisher skips as
		// incomplete.
		skipped        bool
		rate, channels int
	}{
		{"to another output mid-track", toStereo, true, 48000, 2},
		{"and back", func(r *rig) {
			toStereo(r)
			r.setFormat(mono)
			r.sound(1, 4000)
		}, true, 44100, 1},
		// 1 s into the track, its take goes on in the new stream.
		{"a call takes the headset", func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.setFormat(call)
			r.sound(1, 2000)
		}, false, 16000, 1},
		// Named before any audio, the track is announced in the format the
		// session guessed.
		{"first audio in another format", func(r *rig) {
			r.setFormat(f48)
			r.track(a, 0)
			r.status(meta.Playing)
			r.quiet(300)
			r.sound(1, 2000)
		}, false, 48000, 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := newRig(t, nil, endOnStop)
			c.script(r)
			m := model.New()
			r.mu.Lock()
			wire := append([]proto.Event(nil), r.wire...)
			r.mu.Unlock()
			for _, ev := range wire {
				m.Apply(ev)
			}
			if c.skipped {
				// What the finisher, which the rig does not run, says of
				// the take cut short: only 5000 of 60000 ms played, not
				// kept.
				m.Apply(proto.Event{Method: proto.EventTrackSkipped, Params: []byte(`{"id":"t-001","reason":"incomplete"}`)})
			}
			cur := m.Snapshot().Current
			if cur == nil || cur.ID != "t-001" {
				t.Fatalf("the card shows %+v, want A's take t-001\n%s", cur, strings.Join(r.lines(), "\n"))
			}
			if skipped := cur.Status == model.Skipped; skipped != c.skipped {
				t.Errorf("the card's take is %s, skipped %v; want %v", cur.Status, skipped, c.skipped)
			}
			if cur.SourceRate != c.rate || cur.SourceChannels != c.channels {
				t.Errorf("the card says %d Hz %d ch, want %d Hz %d ch, the format captured now", cur.SourceRate, cur.SourceChannels, c.rate, c.channels)
			}
		})
	}
}
