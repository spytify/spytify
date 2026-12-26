package core

import (
	"fmt"
	"sort"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
)

// A Paused told more than lateNotifyMs after the sound stopped, on a
// stream that carries silence while paused as Windows' does, leaves the
// silence before that in the take: the take is not saved, as when such a
// status came as a seek before #1001, and the next track is cut where it
// starts. Told sooner, the pause is cut out and every take is saved.
func TestALatePauseLeavesNoFile(t *testing.T) {
	for _, notify := range []int64{0, 900, 1100, 2000, 3000} {
		t.Run(fmt.Sprintf("paused told %d ms late", notify), func(t *testing.T) {
			tl := &fake.Timeline{Name: "late-pause", Rate: 44100, Channels: 2, Seed: 19, LeadInMs: 500, TailMs: 1500, PauseSilence: true}
			tl.Items = []fake.Item{
				{ID: "/com/fake/track/1", Artists: []string{"Velvet Static"}, Title: "Slow News", Album: "Told Late", LengthMs: 20000, GapMs: 1000, Seed: 301,
					PauseAtMs: 4000, PauseMs: 5000, PauseNotifyMs: notify},
				{ID: "/com/fake/track/2", Artists: []string{"Velvet Static"}, Title: "Four and a Half", Album: "Told Late", LengthMs: 10000, GapMs: 1000, Seed: 302},
				{ID: "/com/fake/track/3", Artists: []string{"Velvet Static"}, Title: "Behind the News", Album: "Told Late", LengthMs: 9000, GapMs: 1000, Seed: 303},
			}
			first := fake.Expect{Item: 0, Saved: true}
			if notify > lateNotifyMs {
				first = fake.Expect{Item: 0, Saved: false, Reason: "late_pause"}
			}
			expect := []fake.Expect{first, {Item: 1, Saved: true}, {Item: 2, Saved: true}}
			s := newScenario(t, tl, nil)
			s.run(t, tl)
			for _, p := range fake.Verify(tl, expect, -1, s.out, s.events.all()) {
				t.Error(p)
			}
			if t.Failed() {
				t.Log(s.logs.String())
			}
		})
	}
}

// lateEvent is an event sent once the stream reaches ms.
type lateEvent struct {
	ms int64
	e  meta.Event
}

// lateSpan is music of seed, or silence for seed 0, until the stream
// reaches ms.
type lateSpan struct{ until, seed int64 }

// playLate plays audio on r, sending each event before the audio from its
// moment on.
func playLate(r *rig, evs []lateEvent, audio []lateSpan) {
	sort.SliceStable(evs, func(i, j int) bool { return evs[i].ms < evs[j].ms })
	cur, ei := int64(0), 0
	for _, a := range audio {
		for cur < a.until {
			for ei < len(evs) && evs[ei].ms <= cur {
				r.send(evs[ei].e)
				ei++
			}
			next := a.until
			if ei < len(evs) && evs[ei].ms < next {
				next = evs[ei].ms
			}
			if a.seed == 0 {
				r.quiet(next - cur)
			} else {
				r.sound(a.seed, next-cur)
			}
			cur = next
		}
	}
	for ; ei < len(evs); ei++ {
		r.send(evs[ei].e)
	}
}

// lateJobs runs a session on the script and returns the job of each
// title.
func lateJobs(t *testing.T, evs []lateEvent, audio []lateSpan) map[string]string {
	t.Helper()
	r := newRig(t, nil, SessionOptions{EndOnStop: true})
	playLate(r, evs, audio)
	r.send(meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1})
	r.result(t.Name())
	jobs := map[string]string{}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, j := range r.jobs {
		if i := strings.Index(j, `"`); i >= 0 {
			title := j[i+1:]
			jobs[title[:strings.Index(title, `"`)]] = j
		}
	}
	return jobs
}

func lateStatus(ms int64, st meta.Status) lateEvent {
	return lateEvent{ms, meta.Event{Kind: meta.StatusChanged, Status: st, PositionMs: -1}}
}

func lateTrack(ms int64, info meta.TrackInfo) lateEvent {
	return lateEvent{ms, meta.Event{Kind: meta.TrackChanged, Track: info, PositionMs: 0}}
}

// The take paused with its status told late is not saved, and the next
// one is the very file it is when the status comes on time. The pause is
// as the tracker gives it since #1001: Paused and Playing each told as
// late as the media session tells them, with no seek.
func TestALatePauseIsNotSavedAndTheNextTrackIsCutAsOnTime(t *testing.T) {
	b := info("/b", "Four and a Half", 30000)
	cases := []struct {
		name          string
		a             meta.TrackInfo
		pauseAt, back int64 // where A's sound stops, and comes back
		lag, gap      int64
	}{
		{"told 3 s late, gapless", info("/a", "Slow News", 60000), 20000, 25000, 3000, 0},
		{"told 3 s late, 1 s gap", info("/a", "Slow News", 60000), 20000, 25000, 3000, 1000},
		// #963 (internal/meta/testdata/smtc-order-late-status.txt): the
		// position stops at 53010 ms at 21:18:25.6, and the tracker says
		// paused at 21:18:35.8; the capture ends still paused at 21:18:44.
		// Where it plays again, and B, are not in it.
		{"#963: told 10.2 s late", info("/a", "Mr. Sun", 74787), 53010, 83010, 10222, 1000},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			end := c.back + c.a.LengthMs - c.pauseAt
			bSound := end + c.gap
			audio := []lateSpan{{c.pauseAt, 401}, {c.back, 0}, {end, 401}, {bSound, 0}, {bSound + 30000, 402}, {bSound + 31500, 0}}
			script := func(lag int64) []lateEvent {
				return []lateEvent{
					lateStatus(0, meta.Playing), lateTrack(0, c.a),
					lateStatus(c.pauseAt+lag, meta.Paused), lateStatus(c.back+lag, meta.Playing),
					lateTrack(bSound+500, b),
				}
			}
			onTime := lateJobs(t, script(250), audio)
			late := lateJobs(t, script(c.lag), audio)
			if a := onTime[c.a.Title]; strings.Contains(a, "rejected=") {
				t.Errorf("told on time, A is not saved: %s", a)
			}
			if a := late[c.a.Title]; !strings.Contains(a, "rejected=late_pause") {
				t.Errorf("told %d ms late, A is not skipped as late_pause: %q", c.lag, a)
			}
			if late[b.Title] != onTime[b.Title] {
				t.Errorf("told %d ms late, B is not the file it is told on time:\n late:    %s\n on time: %s", c.lag, late[b.Title], onTime[b.Title])
			}
		})
	}
}

// Silence at the end of a track is its own, or the end of the queue: a
// Paused told in it, however late, is no late pause.
func TestSilenceAtATracksEndIsNoLatePause(t *testing.T) {
	a := info("/a", "Slow News", 60000)
	t.Run("the queue ends, paused told 3 s later", func(t *testing.T) {
		jobs := lateJobs(t,
			[]lateEvent{lateStatus(0, meta.Playing), lateTrack(0, a), lateStatus(63000, meta.Paused)},
			[]lateSpan{{60000, 401}, {65000, 0}})
		if j := jobs[a.Title]; j == "" || strings.Contains(j, "rejected=") {
			t.Errorf("A is not saved: %q", j)
		}
	})
	t.Run("paused on time 2 s into the track's own 3 s of silence", func(t *testing.T) {
		b := info("/b", "Four and a Half", 30000)
		jobs := lateJobs(t,
			[]lateEvent{lateStatus(0, meta.Playing), lateTrack(0, a), lateStatus(59000, meta.Paused), lateStatus(62000, meta.Playing), lateTrack(63500, b)},
			[]lateSpan{{57000, 401}, {63000, 0}, {93000, 402}, {94500, 0}})
		if j := jobs[a.Title]; j == "" || strings.Contains(j, "rejected=") {
			t.Errorf("A is not saved: %q", j)
		}
	})
}
