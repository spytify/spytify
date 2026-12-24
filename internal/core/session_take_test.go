package core

import (
	"context"
	"testing"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
)

// A take is written from the ring through the session's own buffer, which
// each write reuses: a disk that stalls a while costs no audio, and every
// 10 ms chunk written allocates nothing (#873).
func TestWritingATakeAllocatesNothing(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	s := r.s
	s.tmpDir = t.TempDir()
	t.Cleanup(s.finish)
	ctx := context.Background()
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.onMeta(ctx, meta.Event{Kind: meta.TrackChanged, Track: info("/x/a", "A", 60000), PositionMs: 0})
	data := music(1).Render(f44, f44.FramesFromMs(2000))
	step := int(f44.FramesFromMs(100)) * f44.FrameBytes()
	for i := 0; i < len(data); i += step {
		s.onChunk(capture.Chunk{Data: data[i:min(i+step, len(data))], Format: f44})
	}
	c := s.cur
	if c == nil || c.ghost || c.w == nil || c.soundAt < 0 {
		t.Fatalf("no take written with its sound: %q", r.lines())
	}
	to := s.ring.End()
	from := to - f44.FramesFromMs(10)
	if n := testing.AllocsPerRun(100, func() { s.write(c, from, to) }); n != 0 {
		t.Fatalf("%v allocations a 10 ms write of the take", n)
	}
}
