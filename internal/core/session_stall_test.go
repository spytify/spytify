package core

import (
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/meta"
)

// An item the player stands at, saying it plays at 0:00 while no sound
// comes, is not started over by the reports that say so. On Windows, the
// player stood 90 s at an ad's start, its media session dating a report at
// 0:00 every 4.5 s, and each report read as the ad started over: the
// window listed 21 ads. Nothing of it played in between: it is one take,
// and a song's file is the one it would be with no stall, from the last
// report on. Started over once some of it was heard, it is two, as before.
func TestAnItemStartedOverBeforeItsFirstSoundIsOneTake(t *testing.T) {
	ad := meta.TrackInfo{Title: "Listen", Artists: []string{"Sponsor"}, LengthMs: 2000}
	song := meta.TrackInfo{Title: "Song", Artists: []string{"X"}, Album: "Y", LengthMs: 3000}
	restart := func(r *rig, it meta.TrackInfo) {
		r.send(meta.Event{Kind: meta.TrackChanged, Track: it, PositionMs: 0, Restart: true})
	}
	plain := func(r *rig, it meta.TrackInfo) {
		r.track(it, 0)
		r.quiet(1500)
		r.sound(3, it.LengthMs)
	}
	stood := func(r *rig, it meta.TrackInfo) {
		r.track(it, 0)
		for range 20 {
			r.quiet(4500)
			restart(r, it)
		}
		r.quiet(1500)
		r.sound(3, it.LengthMs)
	}
	heard := func(r *rig, it meta.TrackInfo) {
		r.track(it, 0)
		r.sound(3, 1000)
		restart(r, it)
		r.rewind(3)
		r.sound(3, it.LengthMs)
	}
	// run plays A, then it as play says, then B, and gives the lines of
	// its takes and jobs.
	run := func(t *testing.T, it meta.TrackInfo, play func(*rig, meta.TrackInfo)) (started, jobs []string, ads int) {
		r := newRig(t, nil, SessionOptions{EndOnStop: true})
		playA(r)
		r.sound(1, 2000)
		play(r, it)
		r.track(trackB, 0)
		r.sound(2, 3000)
		r.quiet(1500)
		r.status(meta.Stopped)
		r.result(it.Title)
		name := `"` + it.Title + `"`
		for _, l := range r.lines() {
			if strings.HasPrefix(l, "started ") && strings.Contains(l, name) {
				started = append(started, l)
			}
		}
		r.mu.Lock()
		for _, l := range r.jobs {
			if strings.Contains(l, name) {
				jobs = append(jobs, l)
			}
		}
		r.mu.Unlock()
		return started, jobs, r.s.Status().Counters.Ads
	}
	for _, c := range []struct {
		name       string
		item       meta.TrackInfo
		play       func(*rig, meta.TrackInfo)
		takes, ads int
	}{
		{"an ad stood at its start", ad, stood, 1, 1},
		{"an ad heard, then over", ad, heard, 2, 2},
		{"a song stood at its start", song, stood, 1, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			started, jobs, ads := run(t, c.item, c.play)
			if len(started) != c.takes {
				t.Errorf("%d takes, want %d:\n%s", len(started), c.takes, strings.Join(started, "\n"))
			}
			if ads != c.ads {
				t.Errorf("%d ads counted, want %d", ads, c.ads)
			}
			if c.ads > 0 {
				return
			}
			_, want, _ := run(t, c.item, plain)
			if len(jobs) != 1 || len(want) != 1 || jobs[0] != want[0] {
				t.Errorf("the song's jobs are\n%s\nwith no stall\n%s", strings.Join(jobs, "\n"), strings.Join(want, "\n"))
			}
		})
	}
}
