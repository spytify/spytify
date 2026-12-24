package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
)

// pauseTimeline is a 4 s track paused once, then a 3 s one.
func pauseTimeline(silence bool, atMs, lengthMs, notifyMs, desyncMs int64) *fake.Timeline {
	tl := &fake.Timeline{Name: "pause", Rate: 44100, Channels: 2, Seed: 12, LeadInMs: 500, TailMs: 1500, PauseSilence: silence}
	tl.Items = []fake.Item{
		{ID: "/com/fake/track/1", Kind: "track", Artists: []string{"Artist"}, Title: "Track A", Album: "Album", LengthMs: 4000, GapMs: 500, Seed: 201,
			PauseAtMs: atMs, PauseMs: lengthMs, PauseNotifyMs: notifyMs, DesyncMs: desyncMs},
		{ID: "/com/fake/track/2", Kind: "track", Artists: []string{"Artist"}, Title: "Track B", Album: "Album", LengthMs: 3000, GapMs: 1000, Seed: 202},
	}
	return tl
}

// A pause at the start, in the middle and at the end of a track, shorter
// than the 20 ms of silence that make a pause and longer, its Paused and
// Playing notifications on time, early or late, with the stream carrying
// silence while paused or going quiet. With no data while paused and
// Paused 300 ms late, the fake player sends Playing before Paused. Today's
// behavior there looks odd: the session stays paused while it records B,
// and cuts the silence out of B and the gap before it.
func TestPinnedPauses(t *testing.T) {
	type pause struct {
		silence         bool
		at, length      int64
		notify, resumed int64
	}
	var cases []pause
	for _, at := range []int64{100, 2000, 3850} {
		for _, length := range []int64{15, 1500} {
			for _, nd := range [][2]int64{{0, 0}, {-150, 0}, {300, 0}, {0, -200}, {0, 250}} {
				cases = append(cases, pause{true, at, length, nd[0], nd[1]})
			}
		}
	}
	for _, nd := range [][2]int64{{0, 0}, {-150, 0}, {300, 0}, {0, -200}, {0, 250}} {
		cases = append(cases, pause{false, 2000, 1500, nd[0], nd[1]})
	}
	cases = append(cases, pause{false, 100, 1500, 0, 0}, pause{false, 3850, 1500, 0, 0})
	for _, c := range cases {
		stream := "silence"
		if !c.silence {
			stream = "nodata"
		}
		name := fmt.Sprintf("pauses/%s/at%d-for%d-notified%+d-resumed%+d", stream, c.at, c.length, c.notify, c.resumed)
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, nil, SessionOptions{EndOnStop: true})
			r.playTimeline(pauseTimeline(c.silence, c.at, c.length, c.notify, c.resumed))
			r.check(name)
		})
	}
}

// fade plays the next ms of music seed fading out, or in, as a player does
// when it pauses and when it resumes.
func (r *rig) fade(seed, ms int64, out bool) {
	from := r.played[seed]
	r.played[seed] = from + ms
	data := pcm.Synth{Seed: seed, FadeInMs: 30}.Render(r.f, r.f.FramesFromMs(from+ms))
	way := "in"
	if out {
		way = "out"
	}
	r.play(fmt.Sprintf("music %d at %dms fading %s", seed, from, way), fading(r.f, data[r.f.FramesFromMs(from)*int64(r.f.FrameBytes()):], out))
}

// fadesAroundAPause plays A paused once by a player that fades out over
// 150 ms when paused and in over 60 ms when resumed: the fades meet where
// the pause is cut out, a dip of 26 dB that is heard, so A is saved marked
// (pause fade).
func fadesAroundAPause(r *rig) {
	a, b := info("/x/a", "A", 3000), info("/x/b", "B", 3000)
	r.status(meta.Playing)
	r.track(a, 0)
	r.quiet(500)
	r.sound(1, 1000)
	r.status(meta.Paused)
	r.fade(1, 150, true)
	r.quiet(500)
	r.status(meta.Playing)
	r.fade(1, 60, false)
	r.sound(1, 1790)
	r.quiet(500)
	r.track(b, 0)
	r.sound(2, 3000)
	r.quiet(1500)
	r.status(meta.Stopped)
}

// recorder.pause_fade_db is the dip that marks a take: at 20 the 26 dB
// fades mark A, at 30 they don't, and 0 never marks a take.
func TestThePauseFadeThresholdSetting(t *testing.T) {
	for limit, marked := range map[float64]bool{20: true, 30: false, 0: false} {
		t.Run(fmt.Sprint(limit), func(t *testing.T) {
			t.Parallel()
			r := newRig(t, map[string]any{"recorder.pause_fade_db": limit}, SessionOptions{EndOnStop: true})
			fadesAroundAPause(r)
			got := r.result("pause fade threshold")
			if !strings.Contains(got, `job t-001 "A"`) {
				t.Fatalf("A was not saved:\n%s", got)
			}
			if strings.Contains(got, "pause-fade") != marked {
				t.Errorf("at %v dB, A marked %v, want %v:\n%s", limit, !marked, marked, got)
			}
		})
	}
}

// A seam still waiting to be measured when the stream's format changes is
// let go: its frame counts in the old stream, and measured in the new one
// it could mark the next take (pause fade) for a dip it does not have
// (#678).
func TestAFormatChangeLetsThePendingSeamGo(t *testing.T) {
	r := bareRig(t, nil, SessionOptions{})
	r.s.formatChange(f44)
	r.s.seam = f44.FramesFromMs(1500)
	r.s.formatChange(pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.S16LE})
	if r.s.seam != 0 {
		t.Fatalf("seam at frame %d after the format change, want none", r.s.seam)
	}
}

// Pauses the timelines cannot play.
func TestPinnedPauseCases(t *testing.T) {
	a, b, c := info("/x/a", "A", 3000), info("/x/b", "B", 3000), info("/x/c", "C", 3000)
	scripts := map[string]func(r *rig){
		"fades-around-a-pause": fadesAroundAPause,
		// The same, Playing noticed 200 ms after the sound came back, as
		// from a player that is polled.
		"fades-around-a-pause-resume-noticed-late": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.status(meta.Paused)
			r.fade(1, 150, true)
			r.quiet(500)
			r.fade(1, 60, false)
			r.sound(1, 140)
			r.status(meta.Playing)
			r.sound(1, 1650)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Next pressed while paused, 1 s before A's declared end: a skip,
		// cut where A stopped. A is cut short, B is whole.
		"track-change-while-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 2000)
			r.status(meta.Paused)
			r.quiet(500)
			r.track(b, 0)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The player pauses at A's end and names B, as at the end of a
		// playlist: A's natural end.
		"track-change-paused-at-the-end": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.status(meta.Paused)
			r.quiet(500)
			r.track(b, 0)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The player fades out as it pauses at A's very end, B is named
		// while paused, and B fades in as play resumes. The dip is where A
		// ends and B begins, found while B's cut is still searched: it is
		// not measured, and A, whole, is not marked (pause fade) (#678).
		"fades-around-a-pause-at-the-end-of-a-track": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 2850)
			r.status(meta.Paused)
			r.fade(1, 150, true)
			r.quiet(500)
			r.track(b, 0)
			r.quiet(500)
			r.status(meta.Playing)
			r.fade(2, 60, false)
			r.sound(2, 2940)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// B starts quietly, gapless after a loud A, and the player pauses
		// 200 ms into it, with no fade. The sound after the pause comes in
		// one chunk too big for the ring, which finds B's cut while A's end
		// is still there: a pause under 300 ms into B is not measured
		// against A's sound, and B is not marked (pause fade) (#678).
		"pause-in-a-quiet-intro-then-a-big-chunk": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.play("square at -12 dBFS", square(r.f, r.f.FramesFromMs(3000), 0.25))
			r.track(info("/x/b", "B", 3800), 0)
			r.play("square at -40 dBFS", square(r.f, r.f.FramesFromMs(200), 0.01))
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Playing)
			r.chunk = r.f.FramesFromMs(3600)
			r.play("square at -40 dBFS, then at -12 dBFS", append(square(r.f, r.f.FramesFromMs(100), 0.01), square(r.f, r.f.FramesFromMs(3500), 0.25)...))
			r.chunk = r.f.FramesFromMs(10)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The session starts on a paused track.
		"session-starts-paused-mid-track": func(r *rig) {
			r.track(a, 1000)
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(1, 2000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// A track at 0 but paused, as a player opened with a track loaded:
		// Record, then Play, records it from its start. It is announced
		// once it plays.
		"session-starts-paused-at-zero": func(r *rig) {
			r.track(a, 0)
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The same, Play pressed 10 s later: the pause is not in A.
		"session-starts-paused-at-zero-for-10s": func(r *rig) {
			r.track(a, 0)
			r.status(meta.Paused)
			r.quiet(10000)
			r.status(meta.Playing)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Next pressed before A ever played: A leaves no take, and B is
		// recorded from its first sound.
		"session-starts-paused-at-zero-then-next": func(r *rig) {
			r.track(a, 0)
			r.status(meta.Paused)
			r.quiet(500)
			r.track(b, 0)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The session starts on a track paused mid-way; its track bar is
		// dragged back to 0, along, and back to 0, all while paused, so no
		// audio comes between the two starts over. Play then records A
		// once, whole, with no empty take before it.
		"restarted-twice-while-paused": func(r *rig) {
			r.track(a, 1000)
			r.status(meta.Paused)
			r.send(meta.Event{Kind: meta.TrackChanged, Track: a, PositionMs: 0, Restart: true})
			r.send(meta.Event{Kind: meta.Seeked, Track: a, PositionMs: 2000})
			r.send(meta.Event{Kind: meta.TrackChanged, Track: a, PositionMs: 0, Restart: true})
			r.status(meta.Playing)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Next pressed twice while paused: A is cut where it stopped, B
		// never played and leaves no take, C is recorded whole.
		"next-twice-while-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.status(meta.Paused)
			r.track(b, 0)
			r.track(c, 0)
			r.status(meta.Playing)
			r.sound(3, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Next, then Previous, while paused: A's first take is cut where
		// it stopped, B leaves no take, and A plays again from its start.
		"next-then-previous-while-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.status(meta.Paused)
			r.track(b, 0)
			r.track(a, 0)
			r.status(meta.Playing)
			r.rewind(1)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// A started over, then Next, while paused: A is cut where it
		// stopped, with no empty take after it, and B is recorded whole.
		"restart-then-next-while-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.status(meta.Paused)
			r.send(meta.Event{Kind: meta.TrackChanged, Track: a, PositionMs: 0, Restart: true})
			r.track(b, 0)
			r.status(meta.Playing)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The session starts on A paused mid-way; Next twice while still
		// paused. Only C, which plays, is recorded.
		"session-starts-paused-mid-track-then-next-twice": func(r *rig) {
			r.track(a, 1000)
			r.status(meta.Paused)
			r.track(b, 0)
			r.track(c, 0)
			r.status(meta.Playing)
			r.sound(3, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Stop before A ever played: nothing is announced or skipped.
		"session-starts-paused-at-zero-then-stop": func(r *rig) {
			r.track(a, 0)
			r.status(meta.Paused)
			r.quiet(500)
			r.stop(true)
		},
		// The player stops before A ever played: A leaves no take, and
		// nothing is said skipped (#729).
		"session-starts-paused-at-zero-then-the-player-stops": func(r *rig) {
			r.track(a, 0)
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Stopped)
		},
		// Paused before the first track's first sound, while its start is
		// still searched.
		"paused-before-the-first-sound": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(300)
			r.status(meta.Paused)
			r.quiet(700)
			r.status(meta.Playing)
			r.quiet(200)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Paused before A was heard, B named during the pause: A never
		// played and leaves no take, and B starts at its first sound.
		"track-change-while-paused-before-any-sound": func(r *rig) {
			r.status(meta.Playing)
			r.quiet(500)
			r.track(a, 0)
			r.quiet(500)
			r.status(meta.Paused)
			r.quiet(500)
			r.track(b, 0)
			r.quiet(300)
			r.status(meta.Playing)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// A's audio ends 500 ms before its declared end, B is named 300 ms
		// later, and the player pauses while B's cut is still searched: the
		// pause cuts back no earlier than a frame into B's search, which
		// finds the cut in that frame of silence: A ends with its own
		// audio, and B starts at its first sound, whole.
		"paused-while-the-next-cut-is-searched": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 2500)
			r.quiet(300)
			r.track(b, 0)
			r.quiet(100)
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The player stops during a pause.
		"stopped-while-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 2000)
			r.status(meta.Paused)
			r.quiet(500)
			r.status(meta.Stopped)
		},
		// Paused twice in one track, the second time with the notification
		// 300 ms late.
		"paused-twice": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 4000), 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.status(meta.Paused)
			r.quiet(400)
			r.status(meta.Playing)
			r.sound(1, 1500)
			r.quiet(300)
			r.status(meta.Paused)
			r.quiet(400)
			r.status(meta.Playing)
			r.sound(1, 1500)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// Paused 300 ms after the audio stopped, and resumed 10 ms later:
		// the silence before the notification is cut back, and the 10 ms
		// after it go with it.
		"paused-late-resumed-at-once": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 3500), 0)
			r.quiet(500)
			r.sound(1, 1500)
			r.quiet(300)
			r.status(meta.Paused)
			r.quiet(10)
			r.status(meta.Playing)
			r.sound(1, 2000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// While paused, the stream carries notes at -30 dBFS with 22 ms and
		// 18 ms of silence between them: only a silence of 20 ms is a pause.
		"notes-while-paused": func(r *rig) {
			note := pcm.Synth{Seed: 8, LevelDB: -30}.Render(r.f, r.f.FramesFromMs(10))
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1500)
			r.status(meta.Paused)
			r.play("note at -30 dBFS", note)
			r.quiet(22)
			r.play("note at -30 dBFS", note)
			r.quiet(18)
			r.play("note at -30 dBFS", note)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(1, 1500)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// While paused, the stream carries a note under the silence
		// threshold for 10 ms, shorter than a pause, then silence.
		"quiet-note-while-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1500)
			r.status(meta.Paused)
			r.play("music at -60 dBFS", pcm.Synth{Seed: 7, LevelDB: -60}.Render(r.f, r.f.FramesFromMs(10)))
			r.quiet(15)
			r.play("music at -60 dBFS", pcm.Synth{Seed: 7, LevelDB: -60}.Render(r.f, r.f.FramesFromMs(10)))
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(1, 1500)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The stream goes on playing for 200 ms after Paused, as a player
		// that notifies before its buffer runs out.
		"audio-after-paused": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1500)
			r.status(meta.Paused)
			r.sound(1, 200)
			r.quiet(500)
			r.status(meta.Playing)
			r.sound(1, 1300)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
	}
	for _, name := range sortedKeys(scripts) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, nil, SessionOptions{EndOnStop: true})
			scripts[name](r)
			r.check("pausecases/" + name)
		})
	}
}
