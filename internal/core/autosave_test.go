package core

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

// savedPartial reports whether the take of title was saved on its own as
// "<title> (partial)", never offered to Keep anyway.
func savedPartial(t *testing.T, s *scenario, title string) {
	t.Helper()
	f := finished(t, s, idOf(s, title))
	if !f.Partial || !strings.HasSuffix(f.Path, title+" (partial).wav") {
		t.Errorf("%s: saved %+v, want %q (partial)", title, f, title)
	}
	if got := keepable(s, title); len(got) > 0 {
		t.Errorf("%s: keepable %v, want never: it was saved", title, got)
	}
}

// heldForKeep reports whether the take of title was skipped as incomplete
// and offered to Keep anyway, keepable as want says, with no file.
func heldForKeep(t *testing.T, s *scenario, title string, want []bool) {
	t.Helper()
	saved, skipped := outcome(t, s)
	if slices.Contains(saved, title) || skipped[title] != proto.SkipIncomplete {
		t.Errorf("%s: saved %v, skipped %v, want skipped incomplete", title, saved, skipped)
	}
	if got := keepable(s, title); !slices.Equal(got, want) {
		t.Errorf("%s: keepable %v, want %v", title, got, want)
	}
}

// A track cut short by Next is saved partial with recorder.auto_save_partial
// once recorder.min_take_s of it played; shorter, or with the setting off,
// it waits for Keep anyway as before.
func TestAutoSavePartialSavesATrackCutShort(t *testing.T) {
	// Fast Forward plays 9.5 s of its 30 s; Stay Awhile, saved next, lets a
	// held take go.
	for name, c := range map[string]struct {
		extra map[string]any
		saved bool
	}{
		"off":                 {map[string]any{"recorder.auto_save_partial": false, "recorder.min_take_s": 5}, false},
		"on, under 10 s":      {map[string]any{"recorder.auto_save_partial": true}, false},
		"on, over 5 s":        {map[string]any{"recorder.auto_save_partial": true, "recorder.min_take_s": 5}, true},
		"on, with no minimum": {map[string]any{"recorder.auto_save_partial": true, "recorder.min_take_s": 0}, true},
	} {
		t.Run(name, func(t *testing.T) {
			tl := loadTimeline(t, "control")
			s := newScenario(t, tl, c.extra)
			s.run(t, tl)
			if c.saved {
				savedPartial(t, s, "Fast Forward")
			} else {
				heldForKeep(t, s, "Fast Forward", []bool{true, false})
			}
			if saved, _ := outcome(t, s); !slices.Contains(saved, "Stay Awhile (Radio Edit)") {
				t.Errorf("saved %v, want the next track too", saved)
			}
		})
	}
}

// With recorder.auto_save_partial, each part of a track moved along its
// track bar is saved partial once recorder.min_take_s of it played: the
// take before the jump, and the one after it (#1087).
func TestAutoSavePartialSavesEachPartOfASeekedTrack(t *testing.T) {
	// Back Again plays 4 s, jumps back to 1.5 s and plays 4.5 s more.
	tl := loadTimeline(t, "seek")
	s := newScenario(t, tl, map[string]any{"recorder.auto_save_partial": true, "recorder.min_take_s": 3})
	s.run(t, tl)
	ids := idsOf(s, "Back Again")
	if len(ids) != 2 {
		t.Fatalf("Back Again has takes %v, want two", ids)
	}
	for i, want := range []int64{4000, 4500} {
		if f := finished(t, s, ids[i]); !f.Partial || f.DurationMs < want-500 || f.DurationMs > want+100 {
			t.Errorf("part %d of Back Again saved %+v, want %d ms, partial", i+1, f, want)
		}
	}
	if got := keepable(s, "Back Again"); len(got) > 0 {
		t.Errorf("Back Again keepable %v, want never: it was saved", got)
	}
}

// A take ended by Stop now is saved partial; one under recorder.min_take_s
// is held for Keep anyway after the session, as with the setting off.
func TestAutoSavePartialSavesATakeStoppedNow(t *testing.T) {
	for name, c := range map[string]struct {
		min   int
		saved bool
	}{"over the minimum": {1, true}, "under the minimum": {10, false}} {
		t.Run(name, func(t *testing.T) {
			tl := loadTimeline(t, "basic")
			s := newScenario(t, tl, map[string]any{"recorder.auto_save_partial": true, "recorder.min_take_s": c.min})
			// Paper Lanterns starts at 6.5 s: stop 2 s into it.
			s.player.At(8500, func() { _, _ = s.core.StopSession(true) })
			runWith(t, s, SessionOptions{EndOnStop: true})
			if c.saved {
				savedPartial(t, s, "Paper Lanterns")
				return
			}
			heldForKeep(t, s, "Paper Lanterns", []bool{true})
			if err := s.core.Keep(idOf(s, "Paper Lanterns")); err != nil {
				t.Fatal(err)
			}
			if f := finished(t, s, idOf(s, "Paper Lanterns")); !f.Partial {
				t.Errorf("kept %+v", f)
			}
		})
	}
}

// Turned on while a track plays, the setting counts for that track.
func TestAutoSavePartialAppliesMidSession(t *testing.T) {
	tl := loadTimeline(t, "control")
	s := newScenario(t, tl, map[string]any{"recorder.auto_save_partial": false, "recorder.min_take_s": 5})
	s.player.At(5000, func() {
		if _, err := s.core.SetSettings(map[string]any{"recorder.auto_save_partial": true}); err != nil {
			t.Errorf("settings.set: %v", err)
		}
	})
	s.run(t, tl)
	savedPartial(t, s, "Fast Forward")
}

// cutShort is a take of 20 s of sound, of a 60 s track, in format f.
func (b *bench) cutShort(id string, f pcm.Format) finishJob {
	b.t.Helper()
	frames := f.FramesFromMs(20_000)
	path := testkit.WriteWAV(b.t, filepath.Join(b.t.TempDir(), id+".wav"), f, pcm.Synth{Seed: 1}.Render(f, frames))
	info := meta.TrackInfo{Title: "Midnight Ferry", Artists: []string{"Neon Harbor"}, LengthMs: 60_000}
	return finishJob{id: id, info: info, tmp: path, format: f, played: frames, length: f.FramesFromMs(60_000)}
}

// A take cut short in a format too poor for music is skipped as low
// quality and held for Keep anyway: the setting saves takes cut short, not
// takes in low quality.
func TestAutoSavePartialLeavesALowQualityTakeToKeepAnyway(t *testing.T) {
	ff := testkit.Need(t, "ffmpeg", encode.Find)
	b := newBench(t, map[string]any{"recorder.auto_save_partial": true, "recorder.min_take_s": 5})
	fin := b.open(ff)
	fin.keep = &keeper{emit: func(string, any) {}}
	fin.enqueue(b.cutShort("s-1", pcm.Format{Rate: 22050, Channels: 1, Sample: pcm.S16LE}))
	fin.wait()
	if saved, skipped := b.outcome("s-1"); saved != "" || skipped != proto.SkipLowQuality {
		t.Fatalf("saved %q, skipped %q, want skipped low_quality", saved, skipped)
	}
	if j, ok := fin.keep.claim("s-1"); !ok || j.rejected != proto.SkipLowQuality {
		t.Fatalf("held %+v, %v, want the take held as low quality", j, ok)
	}
}

// An item that gives no length is saved from recorder.min_take_s on, 10 s
// by default, and skipped as too short under it.
func TestTheShortestTakeToSaveFloorsItemsWithNoLength(t *testing.T) {
	ff := testkit.Need(t, "ffmpeg", encode.Find)
	for name, c := range map[string]struct {
		extra map[string]any
		saved bool
	}{"default 10 s": {nil, true}, "20 s": {map[string]any{"recorder.min_take_s": 20}, false}, "0": {map[string]any{"recorder.min_take_s": 0}, true}} {
		t.Run(name, func(t *testing.T) {
			b := newBench(t, c.extra)
			fin := b.open(ff)
			// 15 s of an item with no length.
			frames := cd.FramesFromMs(15_000)
			path := testkit.WriteWAV(t, filepath.Join(t.TempDir(), "s-1.wav"), cd, pcm.Synth{Seed: 1}.Render(cd, frames))
			fin.enqueue(finishJob{id: "s-1", info: meta.TrackInfo{Title: "Live Stream", Artists: []string{"Neon Harbor"}}, tmp: path, format: cd, played: frames})
			fin.wait()
			saved, skipped := b.outcome("s-1")
			if (saved != "") != c.saved || (!c.saved && skipped != proto.SkipTooShort) {
				t.Fatalf("saved %q, skipped %q, want saved %v", saved, skipped, c.saved)
			}
		})
	}
}
