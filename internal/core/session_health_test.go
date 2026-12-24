package core

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

func statusEvent(st meta.Status) meta.Event {
	return meta.Event{Kind: meta.StatusChanged, Status: st, PositionMs: -1}
}

// A capture that delivers nothing while the player plays is reported once,
// on the tick after captureQuiet, and again after it delivered and stopped
// once more; not while the player is paused or gone. The clock is moved by
// setting when the last chunk came.
func TestPinnedStallAndRecovery(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	s := r.s
	ctx := context.Background()
	long := time.Now().Add(-time.Hour)
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.started = time.Now()
	s.onTick()
	s.started = long
	s.onTick()
	s.onTick()
	s.onChunk(capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44})
	s.onTick()
	s.lastChunk = long
	s.onTick()
	s.onMeta(ctx, statusEvent(meta.Paused))
	s.stalled = false
	s.onTick()
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.onMeta(ctx, meta.Event{Kind: meta.PlayerGone, PositionMs: -1})
	s.onTick()
	want := []string{
		"state waiting",
		"log error: no audio from the capture for 10s while the player plays",
		`error capture_stalled "no audio from the capture for 10s while the player plays"`,
		"log info: audio from the capture again",
		"log error: no audio from the capture for 10s while the player plays",
		`error capture_stalled "no audio from the capture for 10s while the player plays"`,
		"state paused",
		"state waiting",
		"log info: player interface gone",
	}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("trace:\n%q\nwant:\n%q", got, want)
	}
}

// sayingCapture is a capture that says what it knows of itself.
type sayingCapture struct{ capture.Capture }

func (sayingCapture) Health() map[string]string {
	return map[string]string{"capture.backend": "fake", "capture.restarts": "4"}
}

// A stalled capture's report carries what the session knew, before any
// chunk and after some, and what the capture says of itself; its code,
// message and flag stay. A capture that says nothing adds nothing.
func TestAStallSaysWhatWasKnown(t *testing.T) {
	if captureHealth(struct{ capture.Capture }{}) != nil {
		t.Fatal("a capture with no health has some")
	}
	r := bareRig(t, nil, endOnStop)
	s := r.s
	s.deps.health = captureHealth(sayingCapture{})
	var stalls []proto.ErrorEvent
	emit := s.deps.emit
	s.deps.emit = func(method string, payload any) {
		if e, ok := payload.(proto.ErrorEvent); ok && e.Code == proto.ErrorCaptureStalled {
			stalls = append(stalls, e)
		}
		emit(method, payload)
	}
	ctx := context.Background()
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.started = time.Now().Add(-time.Minute)
	s.onTick()
	s.onChunk(capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44})
	s.lastChunk = time.Now().Add(-20 * time.Second)
	s.onTick()
	if len(stalls) != 2 {
		t.Fatalf("%d stalls reported, want 2", len(stalls))
	}
	for i, want := range []struct {
		anyChunk string
		since    int64
	}{{"no", 60000}, {"yes", 20000}} {
		e := stalls[i]
		if e.Msg != "no audio from the capture for 10s while the player plays" || e.Fatal {
			t.Errorf("stall %d: %q fatal=%v", i, e.Msg, e.Fatal)
		}
		since, err := strconv.ParseInt(e.Facts["stall.since_chunk_ms"], 10, 64)
		if err != nil || since < want.since || since > want.since+5000 {
			t.Errorf("stall %d: since_chunk_ms %q, want about %d", i, e.Facts["stall.since_chunk_ms"], want.since)
		}
		delete(e.Facts, "stall.since_chunk_ms")
		wantFacts := map[string]string{"stall.player_status": "Playing", "stall.any_chunk": want.anyChunk, "stall.session_age_s": "60",
			"capture.backend": "fake", "capture.restarts": "4"}
		if !maps.Equal(e.Facts, wantFacts) {
			t.Errorf("stall %d: facts %v, want %v", i, e.Facts, wantFacts)
		}
	}
}

// A capture that hears only silence says what the session knew: the
// player's status and volume, whether any sound came, the track's and the
// session's age and how long ago the computer woke, and what the capture
// says of itself; the player heard check is given the same.
func TestASilenceSaysWhatWasKnown(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	s := r.s
	s.deps.watchSilence = true
	s.deps.health = captureHealth(sayingCapture{})
	var told map[string]string
	s.deps.silence = func(facts map[string]string) { told = facts }
	var silences []proto.ErrorEvent
	emit := s.deps.emit
	s.deps.emit = func(method string, payload any) {
		if e, ok := payload.(proto.ErrorEvent); ok && e.Code == proto.ErrorCaptureSilent {
			silences = append(silences, e)
		}
		emit(method, payload)
	}
	want := map[string]string{"silent.player_status": "Playing", "silent.any_sound": "no", "silent.track_age_s": "60", "silent.session_age_s": "120",
		"silent.since_wake_s": "none", "capture.backend": "fake", "capture.restarts": "4"}
	for _, woke := range []bool{false, true} {
		if woke {
			s.deps.sinceWake = func() (time.Duration, bool) { return 90 * time.Second, true }
			s.volumeLow, s.volumePct = true, 40
			want["silent.since_wake_s"], want["silent.player_volume_pct"] = "90", "40"
			s.hear()
			s.heard = false
		}
		s.onMeta(context.Background(), statusEvent(meta.Playing))
		s.onChunk(capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44})
		s.started, s.trackStarted, s.lastSound = time.Now().Add(-2*time.Minute), time.Now().Add(-time.Minute), time.Now().Add(-time.Hour)
		s.onTick()
		if len(silences) == 0 || !maps.Equal(silences[len(silences)-1].Facts, want) {
			t.Fatalf("woke %v: silences %+v, want the last with facts %v", woke, silences, want)
		}
		if !maps.Equal(told, want) {
			t.Errorf("woke %v: the player heard check was given %v, want %v", woke, told, want)
		}
	}
}

// A session that begins on the track the player shows, paused at its
// start, sees no track start: a silence after Play gives no track age,
// where the age of a zero time said 9223372036 s.
func TestASilenceBeforeAnyTrackStartedHasNoTrackAge(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	s := r.s
	s.tmpDir = t.TempDir()
	// The take still open is closed before its folder is removed, which
	// Windows refuses for an open file.
	t.Cleanup(s.finish)
	s.deps.watchSilence = true
	var told map[string]string
	s.deps.silence = func(facts map[string]string) { told = facts }
	ctx := context.Background()
	s.onMeta(ctx, meta.Event{Kind: meta.TrackChanged, Track: trackA, PositionMs: 0})
	s.onMeta(ctx, statusEvent(meta.Paused))
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.onChunk(capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44})
	s.lastSound = time.Now().Add(-time.Minute)
	s.onTick()
	if told == nil {
		t.Fatalf("no silence told:\n%q", r.lines())
	}
	if got := told["silent.track_age_s"]; got != "none" {
		t.Errorf("silent.track_age_s = %q, want none", got)
	}
}

// A capture that delivers frames, all silent, while the player plays is
// reported once, on the tick after captureQuiet, and withdrawn at the
// first sound, on every system: a player muted in its own volume or in the
// system's mixer gives silence, as macOS does when System Audio Recording
// was refused. Not while the player is paused, nor while the session mutes
// an ad. The clock is moved by setting when the last sound came, and when
// the track started.
func TestPinnedSilentCapture(t *testing.T) {
	silent := capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44}
	loud := capture.Chunk{Data: slices.Repeat([]byte{0x00, 0x40}, len(silent.Data)/2), Format: f44}
	reported := []string{
		"log error: only silence from the capture for 10s while the player plays",
		`error capture_silent "only silence from the capture for 10s while the player plays"`,
		"log info: sound from the capture again",
		`error capture_silent ""`,
	}
	r := bareRig(t, map[string]any{"recorder.mute_ads": true}, endOnStop)
	s := r.s
	s.deps.watchSilence = true
	s.deps.mute = func(bool) error { return nil }
	var told []bool
	s.deps.silence = func(facts map[string]string) { told = append(told, facts != nil) }
	ctx := context.Background()
	long := time.Now().Add(-time.Hour)
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.onChunk(silent)
	s.onTick()
	// Paused, then over an ad, before the track was ever heard: silence
	// for long enough would be reported if the player played it (#691).
	s.onMeta(ctx, statusEvent(meta.Paused))
	s.onChunk(silent)
	s.lastSound = long
	s.onTick()
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.setState(proto.StateAd)
	s.onChunk(silent)
	s.lastSound = long
	s.onTick()
	// The clock starts again after the ad.
	s.setState(proto.StateRecording)
	s.onChunk(silent)
	s.lastSound, s.trackStarted = long, long
	s.onTick()
	s.onChunk(silent)
	s.onTick()
	s.onChunk(loud)
	s.onChunk(loud)
	// The player heard check is told of the silence, and of the
	// first sound; a later sound tells it nothing new.
	want := append([]string{"state waiting", "state paused", "state waiting",
		"state ad", "log info: mute ads: on, volume set in N ms", "state recording", "log info: mute ads: off, volume set in N ms"}, reported...)
	wantTold := []bool{true, false}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("trace:\n%q\nwant:\n%q", got, want)
	}
	if !slices.Equal(told, wantTold) {
		t.Fatalf("player heard check told %v, want %v", told, wantTold)
	}
}

// Only silence is told as soon as no audio is: a muted player gives
// Windows' capture zeros where macOS's tap can give nothing, and Windows
// said so 30 s in, macOS 10 s in. 11 s of silence is reported.
func TestOnlySilenceIsToldAsSoonAsNoAudio(t *testing.T) {
	silent := capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44}
	r := bareRig(t, map[string]any{}, endOnStop)
	s := r.s
	s.deps.watchSilence = true
	s.onMeta(context.Background(), statusEvent(meta.Playing))
	s.onChunk(silent)
	s.lastSound = time.Now().Add(-11 * time.Second)
	s.onTick()
	want := `error capture_silent "only silence from the capture for 10s while the player plays"`
	if got := r.lines(); !slices.Contains(got, want) {
		t.Fatalf("11 s of silence: trace %q, want %q", got, want)
	}
}

// An ad brings no silence warning, muted by the session or not: it may be
// silent, as when the player mutes it. The 10 s start again when it ends.
func TestPinnedNoSilenceWarningOverAnAd(t *testing.T) {
	silent := capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44}
	for _, muted := range []bool{false, true} {
		t.Run(fmt.Sprintf("mute_ads=%v", muted), func(t *testing.T) {
			r := bareRig(t, map[string]any{"recorder.mute_ads": muted}, endOnStop)
			s := r.s
			s.deps.watchSilence = true
			s.deps.mute = func(bool) error { return nil }
			long := time.Now().Add(-time.Hour)
			s.onMeta(context.Background(), statusEvent(meta.Playing))
			s.setState(proto.StateAd)
			s.onChunk(silent)
			s.lastSound = long
			s.onTick()
			s.setState(proto.StateRecording)
			s.onChunk(silent)
			s.onTick()
			afterAd := []string{"state waiting", "state ad", "state recording"}
			if muted {
				afterAd = []string{"state waiting", "state ad", "log info: mute ads: on, volume set in N ms", "state recording", "log info: mute ads: off, volume set in N ms"}
			}
			if got := r.lines(); !slices.Equal(got, afterAd) {
				t.Fatalf("over the ad and just after:\n%q\nwant:\n%q", got, afterAd)
			}
			s.lastSound = long
			s.onTick()
			want := append(slices.Clone(afterAd),
				"log error: only silence from the capture for 10s while the player plays",
				`error capture_silent "only silence from the capture for 10s while the player plays"`)
			if got := r.lines(); !slices.Equal(got, want) {
				t.Fatalf("trace:\n%q\nwant:\n%q", got, want)
			}
		})
	}
}

// A paused player plays nothing: only silence from the capture while it is
// paused brings no silence warning, however long it lasts; played again,
// the same silence does (#691).
func TestNoSilenceWarningWhileThePlayerIsPaused(t *testing.T) {
	silent := capture.Chunk{Data: make([]byte, f44.FramesFromMs(10)*int64(f44.FrameBytes())), Format: f44}
	r := bareRig(t, map[string]any{}, endOnStop)
	s := r.s
	s.deps.watchSilence = true
	ctx := context.Background()
	long := time.Now().Add(-time.Hour)
	warned := func() bool {
		return slices.ContainsFunc(r.lines(), func(l string) bool { return strings.HasPrefix(l, "error capture_silent") })
	}
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.onMeta(ctx, statusEvent(meta.Paused))
	s.onChunk(silent)
	s.lastSound, s.trackStarted = long, long
	s.onTick()
	if warned() {
		t.Fatalf("silence warned while the player is paused:\n%q", r.lines())
	}
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.onChunk(silent)
	s.lastSound, s.trackStarted = long, long
	s.onTick()
	if !warned() {
		t.Fatalf("no silence warning once the player plays again:\n%q", r.lines())
	}
}

// Silence is reported for a track that played captureQuiet with no sound
// since it started, at any point of the session, as when the player is
// muted between two tracks. The quiet end of a song had sound before it,
// and the track after it is watched from its own start. The clock is moved
// by setting when the last sound came and when the track started.
func TestSilenceWarningIsForATrackSilentFromItsStart(t *testing.T) {
	long := time.Now().Add(-time.Hour)
	for _, c := range []struct {
		name string
		// then follows the sound of track A, the session's first.
		then  func(s *Session, next func())
		warns bool
	}{
		{"the quiet end of a track", func(s *Session, next func()) {
			s.lastSound, s.trackStarted = long, long
		}, false},
		{"the next track, silent from its start", func(s *Session, next func()) {
			next()
			s.lastSound, s.trackStarted = long, long
		}, true},
		{"the next track, just after a quiet end", func(s *Session, next func()) {
			s.lastSound = long
			next()
		}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := bareRig(t, nil, endOnStop)
			s := r.s
			s.tmpDir = t.TempDir()
			// The take still open is closed before its folder is removed,
			// which Windows refuses for an open file.
			t.Cleanup(s.finish)
			s.deps.watchSilence = true
			ctx := context.Background()
			s.onMeta(ctx, statusEvent(meta.Playing))
			s.onMeta(ctx, meta.Event{Kind: meta.TrackChanged, Track: trackA, PositionMs: 0})
			play := func(data []byte) {
				step := int(f44.FramesFromMs(10)) * f44.FrameBytes()
				for i := 0; i < len(data); i += step {
					s.onChunk(capture.Chunk{Data: data[i:min(i+step, len(data))], Format: f44})
				}
			}
			play(music(1).Render(f44, f44.FramesFromMs(3000)))
			// B plays with no sound, and A ends.
			next := func() {
				s.onMeta(ctx, meta.Event{Kind: meta.TrackChanged, Track: trackB, PositionMs: 0})
				play(make([]byte, f44.FramesFromMs(3000)*int64(f44.FrameBytes())))
				if !slices.ContainsFunc(r.lines(), func(l string) bool { return strings.HasPrefix(l, `started t-002 "B"`) }) {
					t.Fatalf("B never started:\n%q", r.lines())
				}
			}
			c.then(s, next)
			s.onTick()
			warned := slices.ContainsFunc(r.lines(), func(l string) bool { return strings.HasPrefix(l, "error capture_silent") })
			if warned != c.warns {
				t.Fatalf("silence warned %v, want %v:\n%q", warned, c.warns, r.lines())
			}
		})
	}
}

// A track that had sound and goes digitally silent for 5 s, as a player
// muted in its own volume on Windows does, is reported in its middle: not
// in its first nor its last 10 s, and never for a quiet passage, which
// keeps some signal. With no length known, the zeros must last 15 s. The
// first sound withdraws it.
func TestSilenceWarningForAPlayerMutedMidTrack(t *testing.T) {
	long, unknown := info("/x/long", "Long", 60000), info("/x/unknown", "Unknown", 0)
	quiet := pcm.Synth{Seed: 3, LevelDB: -70, FadeInMs: 30, FadeOut: 30}
	for _, c := range []struct {
		name  string
		track meta.TrackInfo
		// sound and zeros alternate, in ms, from the track's start.
		parts []int64
		// soft plays the parts after the first quietly instead of zeros.
		soft  bool
		warns bool
	}{
		{"muted 6 s in the middle", long, []int64{20000, 6000}, false, true},
		{"muted 4 s in the middle", long, []int64{20000, 4000}, false, false},
		{"a quiet passage of 8 s", long, []int64{20000, 8000}, true, false},
		{"muted from 2 s to 9 s", long, []int64{2000, 7000}, false, false},
		{"muted from 2 s to 16 s", long, []int64{2000, 14000}, false, true},
		{"muted 6 s in the last 10 s", long, []int64{48000, 6000}, false, false},
		{"no length, muted 6 s", unknown, []int64{20000, 6000}, false, false},
		{"no length, muted 16 s", unknown, []int64{20000, 16000}, false, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			r := bareRig(t, nil, endOnStop)
			s := r.s
			s.tmpDir = t.TempDir()
			t.Cleanup(s.finish)
			s.deps.watchSilence = true
			ctx := context.Background()
			s.onMeta(ctx, statusEvent(meta.Playing))
			s.onMeta(ctx, meta.Event{Kind: meta.TrackChanged, Track: c.track, PositionMs: 0})
			play := func(data []byte) {
				step := int(f44.FramesFromMs(100)) * f44.FrameBytes()
				for i := 0; i < len(data); i += step {
					s.onChunk(capture.Chunk{Data: data[i:min(i+step, len(data))], Format: f44})
					s.onTick()
				}
			}
			for i, ms := range c.parts {
				switch {
				case i%2 == 0:
					play(music(1).Render(f44, f44.FramesFromMs(ms)))
				case c.soft:
					play(quiet.Render(f44, f44.FramesFromMs(ms)))
				default:
					play(make([]byte, f44.FramesFromMs(ms)*int64(f44.FrameBytes())))
				}
			}
			told := `error capture_silent "only zeros from the capture in the middle of a track while the player plays"`
			if warned := slices.Contains(r.lines(), told); warned != c.warns {
				t.Fatalf("warned %v, want %v:\n%q", warned, c.warns, r.lines())
			}
			// The take the player went silent in is marked (muted).
			if s.cur.muted != c.warns {
				t.Fatalf("take marked muted %v, want %v", s.cur.muted, c.warns)
			}
			if c.warns {
				play(music(2).Render(f44, f44.FramesFromMs(200)))
				if got := r.lines(); got[len(got)-1] != `error capture_silent ""` {
					t.Fatalf("not withdrawn at the first sound:\n%q", got)
				}
			}
			// The mark goes with the take to the finisher, which names its
			// file and leaves its track unrecorded (#928).
			s.finish()
			var jobs []finishJob
			for len(r.fin.queue) > 0 {
				tk := <-r.fin.queue
				if tk.job != nil {
					jobs = append(jobs, *tk.job)
				}
				r.fin.done(tk)
			}
			if len(jobs) != 1 || jobs[0].muted != c.warns {
				t.Fatalf("handed over %d takes, want one marked muted %v", len(jobs), c.warns)
			}
		})
	}
}

// The player heard check fails while the capture hears only silence, with
// what was known then; the window words why, as the silence warning
// (model.CheckDetail).
func TestPlayerHeardCheck(t *testing.T) {
	same := func(a, b proto.Check) bool {
		return a.Name == b.Name && a.OK == b.OK && a.Detail == b.Detail && maps.Equal(a.Facts, b.Facts)
	}
	if got, want := playerHeardCheck(nil), (proto.Check{ID: proto.CheckPlayerHeard, Name: "player heard", OK: true, Detail: "no silence heard"}); !same(got, want) {
		t.Errorf("with sound: %+v, want %+v", got, want)
	}
	facts := map[string]string{"silent.any_sound": "no"}
	if got, want := playerHeardCheck(facts), (proto.Check{ID: proto.CheckPlayerHeard, Name: "player heard", Detail: "only silence from the capture while the player played", Facts: facts}); !same(got, want) {
		t.Errorf("with only silence: %+v, want %+v", got, want)
	}
}

// The level meter reports the highest peak and the RMS of every sample
// since its last report, at most every 100 ms, and only while recording,
// the track a stop waits for included. The clock is moved by setting when
// the last report went.
func TestPinnedMeter(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	s := r.s
	mono := func(peak, rms float64, frames int) { s.meter([]float64{peak}, []float64{rms}, frames) }
	later := time.Now().Add(time.Hour)
	s.setState(proto.StateRecording)
	mono(-6, -10, 100)
	s.lastLevel = later
	mono(-20, -30, 100)
	mono(-3, -12, 300)
	s.lastLevel = time.Time{}
	mono(-40, pcm.Silence, 100)
	// No samples, no report.
	s.lastLevel = time.Time{}
	mono(-50, -50, 0)
	s.lastLevel = time.Time{}
	mono(pcm.Silence, pcm.Silence, 10)
	s.setState(proto.StatePaused)
	s.lastLevel = time.Time{}
	mono(-1, -1, 100)
	s.setState(proto.StateRecording)
	s.lastLevel = time.Time{}
	mono(-30, -30, 100)
	// Stereo: each channel's, left then right, and the whole's.
	s.lastLevel = time.Time{}
	s.meter([]float64{-6, -20}, []float64{-12, -30}, 100)
	// Stop pressed: the track plays to its end, and is recorded to it.
	s.setState(proto.StateStopping)
	s.lastLevel = time.Time{}
	mono(-25, -25, 100)
	one := func(peak, rms float64) proto.LevelEvent {
		return proto.LevelEvent{PeakDBFS: peak, RMSDBFS: rms, Channels: []proto.ChannelLevel{{PeakDBFS: peak, RMSDBFS: rms}}}
	}
	want := []proto.LevelEvent{
		one(-6, -10),
		one(-3, -14.2),
		one(-120, -120),
		one(-30, -30),
		{PeakDBFS: -6, RMSDBFS: -14.9, Channels: []proto.ChannelLevel{{PeakDBFS: -6, RMSDBFS: -12}, {PeakDBFS: -20, RMSDBFS: -30}}},
		one(-25, -25),
	}
	r.mu.Lock()
	got := append([]proto.LevelEvent(nil), r.levels...)
	r.mu.Unlock()
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("levels %+v, want %+v", got, want)
	}
}

// IdleExit ends a session the player left paused or stopped, with no sound
// for that long, once it has played; not while it plays.
func TestPinnedIdleExit(t *testing.T) {
	r := bareRig(t, nil, SessionOptions{EndOnStop: true, IdleExit: time.Minute})
	s := r.s
	ctx := context.Background()
	long := time.Now().Add(-time.Hour)
	s.started = time.Now()
	s.lastSound = long
	s.onMeta(ctx, statusEvent(meta.Paused))
	s.onTick()
	if s.done {
		t.Fatal("a player that never played ended the session")
	}
	s.onMeta(ctx, statusEvent(meta.Playing))
	s.lastSound = long
	s.lastChunk = time.Now()
	s.onTick()
	if s.done {
		t.Fatal("a playing player ended the session")
	}
	s.onMeta(ctx, statusEvent(meta.Paused))
	s.lastSound = time.Now()
	s.onTick()
	if s.done {
		t.Fatal("a player paused a moment ago ended the session")
	}
	s.lastSound = long
	s.onTick()
	if !s.done {
		t.Fatal("an idle player did not end the session")
	}
	want := []string{"state paused", "state waiting", "state paused", "log info: player idle for 1m0s, ending the session"}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("trace:\n%q\nwant:\n%q", got, want)
	}
}

// The capture's format, fit for music or too poor (a headset in call
// mode), changing between and within tracks.
func TestPinnedFormats(t *testing.T) {
	call := pcm.Format{Rate: 16000, Channels: 1, Sample: pcm.S16LE}
	f48 := pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.S16LE}
	a, b := info("/x/a", "A", 3000), info("/x/b", "B", 3000)
	scripts := map[string]func(r *rig){
		// A call takes the headset 1 s into A, and ends 1 s into B. Each
		// plays on in the new stream for what is left of its length: its
		// file misses the second in the other format, and B is cut at A's
		// end.
		"call-during-a-track": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 1000)
			r.setFormat(call)
			r.sound(1, 2000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 1000)
			r.setFormat(f44)
			r.sound(2, 2000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The call comes 2.5 s into a 6 s A: more than the 2 s a take may
		// miss, so A is cut short. B is still cut at A's end.
		"call-2.5s-into-a-track": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 6000), 0)
			r.quiet(500)
			r.sound(1, 2500)
			r.setFormat(call)
			r.sound(1, 3500)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// A plays 200 ms past its declared end, gapless, into B's take, and
		// the stream is made again then. Sound shorter than the cut's
		// window is not B playing: B starts over in the new stream with its
		// whole length, and C is cut at its end (#734).
		"format-change-after-the-last-track-ran-over": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.track(b, 0)
			r.sound(1, 200)
			r.setFormat(f48)
			r.sound(2, 3000)
			r.track(info("/x/c", "C", 3000), 0)
			r.sound(3, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The session starts in a call.
		"starts-in-a-call": func(r *rig) {
			r.setFormat(call)
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The stream is made again at 48 kHz 4 s into an 8 s track, with
		// no track change: the rest of it is not recorded.
		"format-change-mid-track": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 8000), 0)
			r.quiet(500)
			r.sound(1, 4000)
			r.setFormat(f48)
			r.sound(1, 4000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The stream is made again 500 ms after B was cut: B is in the new
		// stream.
		"format-change-just-after-a-cut": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.quiet(500)
			r.setFormat(f48)
			r.quiet(200)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The stream is made again while B's cut is still searched. Today's
		// behavior, which looks odd: B's track.started names the old
		// format as its source.
		"format-change-with-a-change-pending": func(r *rig) {
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.quiet(100)
			r.track(b, 0)
			r.quiet(100)
			r.setFormat(f48)
			r.quiet(200)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The player is heard of before any audio, which then comes at
		// 48 kHz.
		"metadata-before-audio-in-another-format": func(r *rig) {
			r.setFormat(f48)
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The stream is made again twice before the next track is named.
		"two-format-changes-before-a-track": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 5000), 0)
			r.quiet(500)
			r.sound(1, 5000)
			r.setFormat(f48)
			r.quiet(300)
			r.setFormat(f44)
			r.quiet(300)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// After a format change mid-track, a chunk larger than the ring
		// comes before the next track is named.
		"big-chunk-after-a-format-change": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 9000), 0)
			r.quiet(500)
			r.sound(1, 4000)
			r.setFormat(f48)
			r.sound(1, 500)
			r.chunk = r.f.FramesFromMs(4500)
			r.sound(1, 4500)
			r.chunk = r.f.FramesFromMs(10)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The player names A again after the stream was made again in the
		// middle of it.
		"same-track-named-after-a-format-change": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 8000), 0)
			r.quiet(500)
			r.sound(1, 4000)
			r.setFormat(f48)
			r.sound(1, 500)
			r.track(info("/x/a", "A", 8000), -1)
			r.sound(1, 3500)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The stream is made again before any track is named.
		"format-change-while-waiting": func(r *rig) {
			r.status(meta.Playing)
			r.quiet(300)
			r.setFormat(f48)
			r.quiet(300)
			r.track(b, 0)
			r.quiet(200)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The session starts at the very start of A, before any audio, which
		// then comes at 48 kHz.
		"fresh-start-before-audio-in-another-format": func(r *rig) {
			r.setFormat(f48)
			r.track(a, 0)
			r.status(meta.Playing)
			r.quiet(300)
			r.sound(1, 3000)
			r.quiet(500)
			r.track(b, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// The session starts 1 s before A's end, and Next is pressed before
		// any audio, which then comes at 48 kHz. The window where the
		// skip's edge is searched is carried over in milliseconds, so B is
		// cut at the edge, 290 ms in, not at A's length (#744).
		"skip-before-audio-in-another-format": func(r *rig) {
			r.setFormat(f48)
			r.track(a, 2000)
			r.status(meta.Playing)
			r.track(b, 0)
			r.play("square at -12 dBFS", square(r.f, r.f.FramesFromMs(290), 0.25))
			r.play("square 20.5 dB lower", square(r.f, 50, 0.25*math.Pow(10, -20.5/20)))
			r.play("square at -12 dBFS", square(r.f, r.f.FramesFromMs(3000), 0.25))
			r.quiet(1500)
			r.status(meta.Stopped)
		},
		// A format change and the end of playback in the 3 s after it.
		"stopped-after-a-format-change": func(r *rig) {
			r.status(meta.Playing)
			r.track(info("/x/a", "A", 8000), 0)
			r.quiet(500)
			r.sound(1, 4000)
			r.setFormat(f48)
			r.sound(1, 1000)
			r.status(meta.Stopped)
		},
	}
	for _, name := range sortedKeys(scripts) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := newRig(t, nil, endOnStop)
			scripts[name](r)
			r.check("formats/" + name)
		})
	}
}

// With the output disk full, the take is skipped and the session stops at
// once, pausing the player when recorder.pause_on_disk_full asks for it.
func TestPinnedDiskFull(t *testing.T) {
	old := diskFree
	defer func() { diskFree = old }()
	for _, c := range []struct {
		name  string
		pause bool
		// fullFrom is the take from which the disk is full.
		fullFrom int32
		// script is what the player and the capture do; nil plays A then
		// B.
		script func(r *rig)
	}{
		{"first-take", true, 1, nil},
		{"first-take-no-pause", false, 1, nil},
		{"second-take", true, 2, nil},
		// The disk is full when A is named again after a format change:
		// the session ends there, not at B (#568).
		{"after-a-format-change", true, 2, func(r *rig) {
			a := info("/x/a", "A", 8000)
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 4000)
			r.setFormat(pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.S16LE})
			r.sound(1, 500)
			r.track(a, -1)
			r.sound(1, 3500)
			r.quiet(500)
			r.track(trackB, 0)
			r.sound(2, 3000)
			r.quiet(1500)
			r.status(meta.Stopped)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			var takes atomic.Int32
			diskFree = func(string) (int64, bool) {
				if takes.Add(1) >= c.fullFrom {
					return 10 << 20, true
				}
				return 10 << 30, true
			}
			r := newRig(t, map[string]any{"recorder.pause_on_disk_full": c.pause}, endOnStop)
			if c.script != nil {
				c.script(r)
			} else {
				playA(r)
				thenB(r)
			}
			r.check("diskfull/" + c.name)
			if c.pause {
				waitFor(t, func() bool { return slices.Contains(r.sent(), proto.CmdPause) }, "player.control pause")
			}
		})
	}
}

// A player whose volume cannot be set is written down in the log, and the
// session goes on.
func TestPinnedMuteFailure(t *testing.T) {
	r := bareRig(t, map[string]any{"recorder.mute_ads": true}, endOnStop)
	r.s.deps.mute = func(bool) error { return errors.New("no volume control") }
	r.s.setState(proto.StateAd)
	r.s.setState(proto.StateRecording)
	want := []string{"state ad", "log info: mute ads: no volume control", "state recording", "log info: mute ads: no volume control"}
	if got := r.lines(); !slices.Equal(got, want) {
		t.Fatalf("trace:\n%q\nwant:\n%q", got, want)
	}
}

// A skip to the next track the player refuses is written down in the log.
func TestPinnedSkipForwardFailure(t *testing.T) {
	r := bareRig(t, map[string]any{"recorder.duplicates": "skip", "recorder.skip_duplicates_forward": true}, endOnStop)
	r.alreadyRecorded("Artist", "A")
	r.s.deps.control = func(proto.PlayerCmd) error { return errors.New("not now") }
	seg := &segment{info: trackA, format: f44}
	r.s.classify(seg)
	r.s.announce(seg)
	waitFor(t, func() bool { return slices.Contains(r.lines(), "log info: skip to next: not now") }, "log of the refused skip")
}

// A temp file that cannot be made, its name taken by a folder, skips its
// take with an error; the output folder is still there, so the session goes
// on. Today's behavior, which looks odd: the take reports the recording
// state, and is said skipped only at its end.
func TestPinnedTempFileCannotBeMade(t *testing.T) {
	r := newRig(t, nil, endOnStop)
	if err := os.MkdirAll(filepath.Join(r.out, ".spytify", "t-002.wav"), 0o755); err != nil {
		t.Fatal(err)
	}
	r.describe("a folder is in the way of t-002's temp file")
	playA(r)
	r.sound(1, 2000)
	r.quiet(500)
	r.track(trackB, 0)
	r.sound(2, 3000)
	r.quiet(500)
	r.track(info("/x/c", "C", 3000), 0)
	r.sound(3, 3000)
	r.quiet(1500)
	r.status(meta.Stopped)
	r.check("health/temp-file-cannot-be-made")
}

// A session with no timeline, as the player watch reports it, goes to the
// window with what the session knew: the player's status, whether a take
// was going on, and how long ago the computer woke (#933).
func TestANoTimelineSaysWhatWasKnown(t *testing.T) {
	for _, inTake := range []bool{false, true} {
		t.Run(fmt.Sprintf("in a take %v", inTake), func(t *testing.T) {
			r := bareRig(t, nil, endOnStop)
			s := r.s
			s.tmpDir = t.TempDir()
			t.Cleanup(s.finish)
			var reports []proto.ErrorEvent
			emit := s.deps.emit
			s.deps.emit = func(method string, payload any) {
				if e, ok := payload.(proto.ErrorEvent); ok && e.Code == proto.ErrorNoTimeline {
					reports = append(reports, e)
				}
				emit(method, payload)
			}
			s.deps.sinceWake = func() (time.Duration, bool) { return 90 * time.Second, true }
			ctx := context.Background()
			s.onMeta(ctx, statusEvent(meta.Playing))
			if inTake {
				// A track under way, its take started: the report says the
				// recording was in it (#945).
				s.onMeta(ctx, meta.Event{Kind: meta.TrackChanged, Track: info("/x/a", "A", 60000), PositionMs: 0})
				data := music(1).Render(f44, f44.FramesFromMs(2000))
				step := int(f44.FramesFromMs(100)) * f44.FrameBytes()
				for i := 0; i < len(data); i += step {
					s.onChunk(capture.Chunk{Data: data[i:min(i+step, len(data))], Format: f44})
				}
				if s.cur == nil || s.cur.ghost {
					t.Fatalf("no take under way: %q", r.lines())
				}
			}
			from := map[string]string{"smtc.reads": "2", "smtc.back": "yes"}
			s.onMeta(ctx, meta.Event{Kind: meta.NoTimeline, PositionMs: -1, Facts: from})
			want := map[string]string{"smtc.reads": "2", "smtc.back": "yes", "smtc.player_status": "Playing", "smtc.in_take": yesNo(inTake), "smtc.since_wake_s": "90"}
			if len(reports) != 1 || !maps.Equal(reports[0].Facts, want) || reports[0].Msg == "" {
				t.Fatalf("reports %+v, want one with facts %v", reports, want)
			}
			if len(from) != 2 {
				t.Errorf("the watch's facts were changed: %v", from)
			}
		})
	}
}
