package core

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/pkg/proto"
)

// calls are the arguments of every run of the fake ffmpeg but those that
// find it and list its encoders, which it does not note.
func (f *fakeEncoder) calls() []string {
	b, _ := os.ReadFile(f.log)
	if s := strings.TrimSpace(string(b)); s != "" {
		return strings.Split(s, "\n")
	}
	return nil
}

// finishedOf are the track.finished events of a scenario.
func finishedOf(s *scenario) []proto.TrackFinishedEvent {
	var out []proto.TrackFinishedEvent
	for _, ev := range s.events.all() {
		var f proto.TrackFinishedEvent
		if ev.Method == proto.EventTrackFinished && ev.Decode(&f) == nil {
			out = append(out, f)
		}
	}
	return out
}

// Each saved track runs ffmpeg once, its tags and cover written with its
// audio, and once more to measure its loudness when normalized: not a
// second time to tag the file, which rewrote it whole (#837).
func TestASavedTrackRunsFFmpegOnceForItsAudioAndTags(t *testing.T) {
	for _, c := range []struct {
		normalize bool
		perTrack  int
	}{{false, 1}, {true, 2}} {
		s, ff := fakeScenario(t, "settings", "gate", map[string]any{"tags.cover": true, "recorder.normalize": c.normalize})
		ff.open(t)
		runWith(t, s, SessionOptions{EndOnStop: true})
		tracks := finishedOf(s)
		for _, f := range tracks {
			if !f.Tagged {
				t.Errorf("normalize %v: %s saved untagged", c.normalize, f.Path)
			}
		}
		if runs := ff.calls(); len(tracks) == 0 || len(runs) != c.perTrack*len(tracks) {
			t.Errorf("normalize %v: %d ffmpeg runs for %d tracks, want %d each:\n%s", c.normalize, len(runs), len(tracks), c.perTrack, strings.Join(runs, "\n"))
		}
	}
}

// A track whose tags ffmpeg cannot write with its audio is encoded again
// without them and saved all the same, as when tagging was a run of its own.
func TestATrackWhoseTagsFailIsSavedUntagged(t *testing.T) {
	t.Setenv("SPYTIFY_FAKE_FFMPEG_REFUSE", "-id3v2_version 3")
	s, ff := fakeScenario(t, "settings", "refuse", map[string]any{"tags.cover": true})
	ff.open(t)
	runWith(t, s, SessionOptions{EndOnStop: true})
	saved := finishedOf(s)
	for _, f := range saved {
		if f.Tagged {
			t.Errorf("%s: tagged, though its tags were refused", f.Path)
		}
	}
	if len(saved) == 0 || !strings.Contains(s.logs.String(), "tags not written") {
		t.Fatalf("%d saved; log:\n%s", len(saved), s.logs)
	}
	// One run refused with its tags, then one without, per track.
	if runs := ff.calls(); len(runs) != 2*len(saved) {
		t.Errorf("%d ffmpeg runs for %d tracks, want 2 each:\n%s", len(runs), len(saved), strings.Join(runs, "\n"))
	}
	if errs := errorsOf(s); len(errs) != 0 {
		t.Errorf("errors %+v", errs)
	}
}

// An encode that outlasts the cover's deadline is saved all the same: the
// deadline was shared with ffmpeg and killed a long track's encode, which
// Windows reports as a bare "exit status 1" (#956).
func TestAnEncodeLongerThanTheCoverDeadlineIsSaved(t *testing.T) {
	// Each run takes 2 s, twice the deadline.
	t.Setenv("SPYTIFY_FAKE_FFMPEG_US", "2500000")
	old := tagTimeout
	tagTimeout = time.Second
	t.Cleanup(func() { tagTimeout = old })

	s, _ := fakeScenario(t, "basic", "quick", nil)
	runWith(t, s, SessionOptions{EndOnStop: true})
	if saved, skipped := outcome(t, s); len(saved) != 3 || len(skipped) != 0 {
		t.Errorf("saved %v skipped %v, want the 3 tracks saved\n%s", saved, skipped, s.logs)
	}
	for _, e := range errorsOf(s) {
		t.Errorf("%s: %s", e.Code, e.Msg)
	}
}
