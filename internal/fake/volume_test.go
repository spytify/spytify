package fake

import (
	"context"
	"encoding/binary"
	"math"
	"testing"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
)

// played keeps the frames a player gives and the events it tells.
type played struct {
	frames []byte
	format pcm.Format
	events []meta.Event
}

func (r *played) Chunk(_ context.Context, c capture.Chunk) error {
	r.frames, r.format = append(r.frames, c.Data...), c.Format
	return nil
}

func (r *played) Event(_ context.Context, e meta.Event) error {
	r.events = append(r.events, e)
	return nil
}

func s16At(b []byte, frame int64, f pcm.Format) int16 {
	return int16(binary.LittleEndian.Uint16(b[frame*int64(f.FrameBytes()):]))
}

// The player plays at the volume Spytify sets, as a real one's capture
// does: half at 50 %, nothing at 0 (recorder.mute_ads), all of it at 100 %
// (full_volume).
func TestThePlayerPlaysAtItsVolume(t *testing.T) {
	tl := load(t, "basic")
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	f, source, err := tl.ItemAudio(0)
	if err != nil {
		t.Fatal(err)
	}
	if err := p.SetVolume(0.5); err != nil {
		t.Fatal(err)
	}
	// The first item plays from 500 ms (the lead-in) to 5.5 s.
	p.At(2000, func() { _ = p.SetVolume(0) })
	p.At(4000, func() { _ = p.SetVolume(1) })
	got := &played{}
	if err := p.Run(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	lead := f.FramesFromMs(tl.LeadInMs)
	for _, c := range []struct {
		ms   int64
		gain float64
	}{{1000, 0.5}, {1900, 0.5}, {2100, 0}, {3900, 0}, {4100, 1}, {5400, 1}} {
		at := f.FramesFromMs(c.ms)
		src := s16At(source, at-lead, f)
		want := int16(math.Round(float64(src) * c.gain))
		if g := s16At(got.frames, at, f); g != want {
			t.Errorf("at %d ms the player played %d, want %d (source %d at %.0f%%)", c.ms, g, want, src, c.gain*100)
		}
	}
	if v, _ := p.Volume(); v != 1 {
		t.Errorf("the volume is %v, want 1", v)
	}
}

// An item muted in the player's own volume plays zeros for that stretch,
// and the player says nothing of it, as on Windows (#927): only the
// samples tell.
func TestAnItemMutedInThePlayersOwnVolumePlaysZeros(t *testing.T) {
	tl := load(t, "muted-mid-track")
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	f, source, err := tl.ItemAudio(0)
	if err != nil {
		t.Fatal(err)
	}
	got := &played{}
	if err := p.Run(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	lead := f.FramesFromMs(tl.LeadInMs)
	fb := int64(f.FrameBytes())
	item := got.frames[lead*fb : lead*fb+int64(len(source))]
	from, to := f.FramesFromMs(12000)*fb, f.FramesFromMs(20000)*fb
	for i, b := range item[from:to] {
		if b != 0 {
			t.Fatalf("the muted stretch has sound %d ms into the item", f.MsFromFrames((from+int64(i))/fb))
		}
	}
	if string(item[:from]) != string(source[:from]) || string(item[to:]) != string(source[to:]) {
		t.Error("the item's audio around its muted stretch is not its own")
	}
	for _, e := range got.events {
		if e.Kind == meta.VolumeChanged {
			t.Errorf("the player told a volume of %v", e.Volume)
		}
	}
}
