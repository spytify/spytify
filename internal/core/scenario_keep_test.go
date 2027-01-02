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
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/place"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

// farFromWhole makes the take a test cuts short far from whole, held for
// Keep anyway, and returns tl: one that played nearly all of its track is
// saved partial by itself. Paper Lanterns, basic's second track, stopped
// 2 s in at 8.5 s, lasts a minute. Skip Ahead, seek's second track, lasts
// 12 s and jumps from 2 s to 9 s: 5 s of it play.
func farFromWhole(tl *fake.Timeline) *fake.Timeline {
	switch tl.Name {
	case "basic":
		tl.Items[1].LengthMs = 60_000
	case "seek":
		tl.Items[1].LengthMs, tl.Items[1].SeekToMs = 12_000, 9_000
	}
	return tl
}

// A take ended by Stop now is not saved, but it can be after the session:
// track.keep saves the part that played as "<title> (partial)".
func TestStopNowTakeCanBeKept(t *testing.T) {
	tl := farFromWhole(loadTimeline(t, "basic"))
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

// Each track.keep says in the log the take it named, or none, and what it
// did: two takes were saved with no Keep anyway press the user knew of,
// and nothing said who asked (#1136).
func TestEachKeepIsLogged(t *testing.T) {
	tl := farFromWhole(loadTimeline(t, "basic"))
	s := newScenario(t, tl, nil)
	// Paper Lanterns starts at 6.5 s: stop 2 s into it.
	s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
	runWith(t, s, SessionOptions{EndOnStop: true})
	id := idOf(s, "Paper Lanterns")
	for _, asked := range []string{"another", id, ""} {
		_ = s.core.Keep(asked)
	}
	finished(t, s, id)
	var got []string
	for line := range strings.Lines(s.logs.String()) {
		if _, keep, ok := strings.Cut(line, "info  track.keep "); ok {
			got = append(got, "track.keep "+strings.TrimSpace(keep))
		}
	}
	want := []string{
		"track.keep for take another: nothing saved, no such take is held",
		"track.keep for take " + id + ": saving " + id + ` "Paper Lanterns" (partial)`,
		"track.keep with no take named: nothing saved, no such take is held",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("logged\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// A take kept once its session ended still gets its cover, though the
// session removed its copies of the player's cover files as it ended.
func TestATakeKeptAfterTheSessionHasItsCover(t *testing.T) {
	ff := testkit.Need(t, "ffmpeg", encode.Find)
	tl := farFromWhole(loadTimeline(t, "basic"))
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
	farFromWhole(tls[0])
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

// A take cut short can still be kept once the next track is saved: a track
// saved whole no longer lets it go, only newer takes held in its place do.
func TestAHeldTakeOutlastsTheNextTrackSaved(t *testing.T) {
	tl := loadTimeline(t, "control")
	s := newScenario(t, tl, nil)
	s.run(t, tl)
	if saved, _ := outcome(t, s); !slices.Contains(saved, "Stay Awhile (Radio Edit)") {
		t.Fatalf("saved %v, want the next track", saved)
	}
	if got := keepable(s, "Fast Forward"); !slices.Equal(got, []bool{true}) {
		t.Fatalf("keepable %v, want still held", got)
	}
	id := idOf(s, "Fast Forward")
	if err := s.core.Keep(id); err != nil {
		t.Fatal(err)
	}
	if f := finished(t, s, id); !f.Partial || !strings.HasSuffix(f.Path, "Fast Forward (partial).wav") {
		t.Fatalf("kept %+v", f)
	}
	s.core.Wait()
	if held, _ := filepath.Glob(filepath.Join(s.out, ".spytify", "*.wav")); len(held) > 0 {
		t.Fatalf("audio left behind: %v", held)
	}
}

// A take moved along its track bar is recorded to its end all the same, so
// keeping it saves all of it, jump included: both sides of a jump ahead.
// One moved back and played to its end played all of its track, some of
// it twice, and is saved partial by itself, with what played twice.
func TestSeekedTakeIsKeptWhole(t *testing.T) {
	tl := farFromWhole(loadTimeline(t, "seek"))
	s := newScenario(t, tl, nil)
	// Skip Ahead is kept as soon as it is held.
	var kept atomic.Bool
	s.events.onEvent = func(ev proto.Event) {
		var k proto.TrackKeepableEvent
		if ev.Method != proto.EventTrackKeepable || ev.Decode(&k) != nil || !k.Keepable || k.ID != idOf(s, "Skip Ahead") || !kept.CompareAndSwap(false, true) {
			return
		}
		if err := s.core.Keep(k.ID); err != nil {
			t.Errorf("keep: %v", err)
		}
	}
	s.run(t, tl)
	if f := finished(t, s, idOf(s, "Skip Ahead")); !f.Partial || f.DurationMs < 4500 {
		t.Fatalf("kept %+v, want the 5 s played", f)
	}
	// Back Again plays 8.5 s of its 6 s, jumping back 2.5 s at 4 s.
	savedPartial(t, s, "Back Again")
	if f := finished(t, s, idOf(s, "Back Again")); f.DurationMs < 7500 {
		t.Fatalf("saved %+v, want the 8.5 s played", f)
	}
}

// A take skipped once it recorded something says how long it recorded, as
// long as the file Keep anyway saves plays: in its track.skipped when the
// recorder skipped it with all of it in hand, as when the player moved on
// mid-way, and in its track.keepable when it was skipped as it played, as
// by Stop or a jump along its track bar (#1121).
func TestASkippedTakeSaysHowLongItRecorded(t *testing.T) {
	for name, c := range map[string]struct {
		timeline, title string
		stopAtMs        int64
		// whole is a take the recorder skipped with all of it in hand.
		whole        bool
		minMs, maxMs int64
	}{
		// Next 10 s into Fast Forward: 9.5 s of its 30 s played.
		"left mid-way": {timeline: "control", title: "Fast Forward", whole: true, minMs: 8500, maxMs: 9600},
		// Paper Lanterns starts at 6.5 s: stop 2 s into it.
		"stopped": {timeline: "basic", title: "Paper Lanterns", stopAtMs: 8500, minMs: 1000, maxMs: 2100},
		// Skip Ahead, made 12 s long, jumps from 2 s to 9 s.
		"moved along its track bar": {timeline: "seek", title: "Skip Ahead", minMs: 4500, maxMs: 5100},
	} {
		t.Run(name, func(t *testing.T) {
			tl := farFromWhole(loadTimeline(t, c.timeline))
			s := newScenario(t, tl, nil)
			// Kept as soon as it is held, the take's file plays as long as
			// Keep anyway's.
			var kept atomic.Bool
			s.events.onEvent = func(ev proto.Event) {
				var k proto.TrackKeepableEvent
				if ev.Method != proto.EventTrackKeepable || ev.Decode(&k) != nil || !k.Keepable || k.ID != idOf(s, c.title) || !kept.CompareAndSwap(false, true) {
					return
				}
				if err := s.core.Keep(k.ID); err != nil {
					t.Errorf("keep: %v", err)
				}
			}
			if c.stopAtMs > 0 {
				s.player.At(c.stopAtMs, func() { _, _ = s.core.StopSession(true) })
			}
			s.run(t, tl)
			id := idOf(s, c.title)
			f := finished(t, s, id)
			skipped, held := int64(-1), int64(-1)
			for _, ev := range s.events.all() {
				var sk proto.TrackSkippedEvent
				var k proto.TrackKeepableEvent
				switch {
				case ev.Method == proto.EventTrackSkipped && ev.Decode(&sk) == nil && sk.ID == id:
					skipped = sk.RecordedMs
				case ev.Method == proto.EventTrackKeepable && ev.Decode(&k) == nil && k.ID == id && k.Keepable:
					held = k.RecordedMs
				}
			}
			if !f.Partial || f.DurationMs < c.minMs || f.DurationMs > c.maxMs {
				t.Fatalf("kept %+v, want %d to %d ms", f, c.minMs, c.maxMs)
			}
			want := int64(0)
			if c.whole {
				want = f.DurationMs
			}
			if skipped != want || held != f.DurationMs {
				t.Fatalf("track.skipped says %d ms and track.keepable %d ms, want %d and %d: the file plays %d ms", skipped, held, want, f.DurationMs, f.DurationMs)
			}
		})
	}
}

// A track that recorded nothing, an ad or a track already recorded, says
// no length with its track.skipped: the window shows its track's.
func TestATrackThatRecordedNothingSaysNoLength(t *testing.T) {
	for _, c := range []struct {
		timeline string
		extra    map[string]any
		reason   proto.SkipReason
	}{
		{"ads", nil, proto.SkipAd},
		{"duplicate", map[string]any{"recorder.duplicates": "skip"}, proto.SkipDuplicate},
	} {
		tl := loadTimeline(t, c.timeline)
		s := newScenario(t, tl, c.extra)
		s.run(t, tl)
		n := 0
		for _, ev := range s.events.all() {
			var sk proto.TrackSkippedEvent
			if ev.Method != proto.EventTrackSkipped || ev.Decode(&sk) != nil {
				continue
			}
			n++
			if sk.Reason != c.reason || sk.RecordedMs != 0 {
				t.Errorf("%s: skipped %+v", c.timeline, sk)
			}
		}
		if n == 0 {
			t.Errorf("%s: nothing skipped", c.timeline)
		}
	}
}

// Before each track, the takes held for Keep anyway give the recording its
// room back, the oldest first: the disk is full, and the recording stops,
// only once none is left to let go.
func TestHeldTakesGiveTheRecordingItsRoomFirst(t *testing.T) {
	old := diskFree
	defer func() { diskFree = old }()
	for _, c := range []struct {
		name string
		// fullWith is how many held takes' files keep the disk under the
		// room the recording needs; with 0, it stays under with none.
		fullWith int
		let      []string
	}{
		{"room-back", 2, []string{"h-0", "h-1"}},
		{"none-left", 0, []string{"h-0", "h-1", "h-2"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			diskFree = old
			tl := loadTimeline(t, "basic")
			s := newScenario(t, tl, nil)
			dir := filepath.Join(s.out, ".spytify")
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			var files []string
			for i := range 3 {
				id := fmt.Sprintf("h-%d", i)
				tmp := filepath.Join(dir, id+".wav")
				if err := os.WriteFile(tmp, []byte("audio"), 0o644); err != nil {
					t.Fatal(err)
				}
				files = append(files, tmp)
				s.core.keep.hold(finishJob{id: id, info: meta.TrackInfo{Title: "Held " + id}, tmp: tmp, played: 1}, proto.SkipIncomplete, 1000)
			}
			diskFree = func(string) (int64, bool) {
				left := 0
				for _, f := range files {
					if _, err := os.Stat(f); err == nil {
						left++
					}
				}
				if c.fullWith == 0 || left >= c.fullWith {
					return place.MinFreeBytes - 100_000_000, true
				}
				return 10 << 30, true
			}
			s.run(t, tl)
			var let []string
			full := -1
			for i, ev := range s.events.all() {
				var k proto.TrackKeepableEvent
				if ev.Method == proto.EventTrackKeepable && ev.Decode(&k) == nil && !k.Keepable {
					if full >= 0 {
						t.Errorf("%s let go after the disk was said full", k.ID)
					}
					let = append(let, k.ID)
				}
				var e proto.ErrorEvent
				if ev.Method == proto.EventError && ev.Decode(&e) == nil && e.Code == proto.ErrorDiskFull && full < 0 {
					full = i
				}
			}
			saved, _ := outcome(t, s)
			if !slices.Equal(let, c.let) {
				t.Errorf("let go %v, want %v", let, c.let)
			}
			if wantFull := c.fullWith == 0; (full >= 0) != wantFull || (len(saved) == 0) != wantFull {
				t.Errorf("disk full %v, saved %v", full >= 0, saved)
			}
		})
	}
}
