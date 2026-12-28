package core

import (
	"bytes"
	"context"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

// A take ended by Stop now is not saved, but it can be after the session:
// track.keep saves the part that played as "<title> (partial)".
func TestStopNowTakeCanBeKept(t *testing.T) {
	tl := loadTimeline(t, "basic")
	s := newScenario(t, tl, nil)
	// Paper Lanterns starts at 6.5 s: stop 2 s into it.
	s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
	runWith(t, s, SessionOptions{EndOnStop: true})
	_, skipped := outcome(t, s)
	if skipped["Paper Lanterns"] != proto.SkipIncomplete || !slices.Equal(keepable(s, "Paper Lanterns"), []bool{true}) {
		t.Fatalf("skipped %v, keepable %v", skipped, keepable(s, "Paper Lanterns"))
	}
	if err := s.core.Keep("another"); err == nil {
		t.Fatal("kept a take that is not held")
	}
	id := idOf(s, "Paper Lanterns")
	if err := s.core.Keep(id); err != nil {
		t.Fatal(err)
	}
	f := finished(t, s, id)
	if !f.Partial || !strings.HasSuffix(f.Path, "Paper Lanterns (partial).wav") || f.DurationMs < 1000 || f.DurationMs > 3000 {
		t.Fatalf("kept %+v", f)
	}
	if !slices.Equal(keepable(s, "Paper Lanterns"), []bool{true, false}) {
		t.Fatalf("keepable %v", keepable(s, "Paper Lanterns"))
	}
	if err := s.core.Keep(id); err == nil {
		t.Fatal("kept the same take twice")
	}
}

// A take kept once its session ended still gets its cover, though the
// session removed its copies of the player's cover files as it ended.
func TestATakeKeptAfterTheSessionHasItsCover(t *testing.T) {
	ff := testkit.Need(t, "ffmpeg", encode.Find)
	tl := loadTimeline(t, "basic")
	s := newScenario(t, tl, map[string]any{"encode.format": "flac", "tags.cover": true})
	// Paper Lanterns starts at 6.5 s: stop 2 s into it.
	s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
	runWith(t, s, SessionOptions{EndOnStop: true})
	id := idOf(s, "Paper Lanterns")
	if err := s.core.Keep(id); err != nil {
		t.Fatal(err)
	}
	f := finished(t, s, id)
	want, err := os.ReadFile(tl.Items[1].Art)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if art, err := ff.Cover(ctx, f.Path); !bytes.Equal(art, want) {
		t.Fatalf("%s: cover of %d bytes, want its own of %d: %v\n%s", filepath.Base(f.Path), len(art), len(want), err, s.logs)
	}
	if left, _ := filepath.Glob(filepath.Join(s.out, ".spytify", "cover-*")); len(left) > 0 {
		t.Fatalf("covers left behind: %v", left)
	}
}

// A take held as a session ended, kept during the next one, gets its own
// cover: the next session copies the player's file covers under the names
// the last one's copies had, once those are gone (#574).
func TestATakeKeptDuringTheNextSessionHasItsOwnCover(t *testing.T) {
	art := filepath.Join(t.TempDir(), "art.jpg")
	var pictures [2][]byte
	for i, name := range []string{"cover-01.jpg", "cover-02.jpg"} {
		b, err := os.ReadFile(filepath.Join("..", "..", "testdata", "covers", name))
		if err != nil {
			t.Fatal(err)
		}
		pictures[i] = b
	}
	var tls []*fake.Timeline
	for range 2 {
		tl := loadTimeline(t, "basic")
		for i := range tl.Items {
			tl.Items[i].Art = art
		}
		tls = append(tls, tl)
	}
	s, ff := fakeSessions(t, tls, "gate", map[string]any{"tags.cover": true, "recorder.duplicates": "suffix"})
	// Once the held take is known, it is kept as the next session's first
	// track starts, before anything of that session is saved.
	var held atomic.Value
	var kept atomic.Bool
	s.events.onEvent = func(ev proto.Event) {
		id, _ := held.Load().(string)
		var tr proto.TrackStartedEvent
		if id == "" || ev.Method != proto.EventTrackStarted || ev.Decode(&tr) != nil || !kept.CompareAndSwap(false, true) {
			return
		}
		if err := s.core.Keep(id); err != nil {
			t.Errorf("keep during the next session: %v", err)
		}
	}
	if err := os.WriteFile(art, pictures[0], 0o644); err != nil {
		t.Fatal(err)
	}
	// Paper Lanterns starts at 6.5 s: stop 2 s into it.
	s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEnded(t, s, 1)
	id := idOf(s, "Paper Lanterns")
	// The first session's take is saved, and its copies of the covers go.
	ff.open(t)
	finished(t, s, idOf(s, "Midnight Ferry"))
	waitFor(t, func() bool {
		left, _ := filepath.Glob(filepath.Join(s.out, ".spytify", "cover-*"))
		return len(left) == 0
	}, "end to the first session's copies of its covers")
	nextSecond()
	if err := os.WriteFile(art, pictures[1], 0o644); err != nil {
		t.Fatal(err)
	}
	held.Store(id)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	awaitEnded(t, s, 2)
	s.core.Wait()
	if f := finished(t, s, id); !f.Partial {
		t.Fatalf("kept %+v", f)
	}
	want := fmt.Sprintf("cover=%08x", crc32.ChecksumIEEE(pictures[0]))
	for _, r := range ff.runs() {
		if strings.Contains(r, "title=Paper Lanterns (partial)") {
			if !strings.HasSuffix(r, want) {
				t.Fatalf("the kept take was encoded with %q, want its own %s\n%s", r[strings.LastIndex(r, " ")+1:], want, s.logs)
			}
			return
		}
	}
	t.Fatalf("no run for the kept take in %q", ff.runs())
}

// Only the last take cut short can be kept, and only until the next track
// is saved: its audio is gone then.
func TestKeepableTakeGoesOnceTheNextTrackIsSaved(t *testing.T) {
	tl := loadTimeline(t, "control")
	s := newScenario(t, tl, nil)
	s.run(t, tl)
	if got := keepable(s, "Fast Forward"); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("keepable %v", got)
	}
	if err := s.core.Keep(idOf(s, "Fast Forward")); err == nil {
		t.Fatal("kept a take that was let go")
	}
	if held, _ := filepath.Glob(filepath.Join(s.out, ".spytify", "*.wav")); len(held) > 0 {
		t.Fatalf("audio left behind: %v", held)
	}
}

// A take moved along its track bar ends there (#1087): kept, it saves what
// played before the jump, and the track goes on in a take of its own.
func TestASeekedTakeKeptHoldsWhatPlayedBeforeTheJump(t *testing.T) {
	tl := loadTimeline(t, "seek")
	s := newScenario(t, tl, nil)
	// Back Again plays 4 s, then jumps back 2.5 s. Its first take is kept
	// as soon as it is held.
	var kept atomic.Bool
	s.events.onEvent = func(ev proto.Event) {
		var k proto.TrackKeepableEvent
		if ev.Method != proto.EventTrackKeepable || ev.Decode(&k) != nil || !k.Keepable || k.ID != idOf(s, "Back Again") || !kept.CompareAndSwap(false, true) {
			return
		}
		if err := s.core.Keep(k.ID); err != nil {
			t.Errorf("keep: %v", err)
		}
	}
	s.run(t, tl)
	f := finished(t, s, idOf(s, "Back Again"))
	if !f.Partial || f.DurationMs < 3500 || f.DurationMs > 4100 {
		t.Fatalf("kept %+v, want the 4 s played before the jump", f)
	}
	if ids := idsOf(s, "Back Again"); len(ids) != 2 {
		t.Fatalf("Back Again has takes %v, want two", ids)
	}
	if got := keepable(s, "Skip Ahead"); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("Skip Ahead keepable %v: the next take held should replace it", got)
	}
}
