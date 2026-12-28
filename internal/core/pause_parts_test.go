package core

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/pkg/proto"
)

// A pause, or a move along the track bar, ends the take: the track goes
// on in a part of its own, which starts after the track's start and is
// never joined to the take before it (#1087).

// keepableOf is every track.keepable take id got, in order.
func keepableOf(s *scenario, id string) []bool {
	var out []bool
	for _, ev := range s.events.all() {
		var k proto.TrackKeepableEvent
		if ev.Method == proto.EventTrackKeepable && ev.Decode(&k) == nil && k.ID == id {
			out = append(out, k.Keepable)
		}
	}
	return out
}

func atoi(s string) int64 {
	n, _ := strconv.ParseInt(s, 10, 64)
	return n
}

// midwayOf says, for each take of title in order, whether it started
// after its track's start.
func midwayOf(s *scenario, title string) []bool {
	var out []bool
	for _, ev := range s.events.all() {
		var tr proto.TrackStartedEvent
		if ev.Method == proto.EventTrackStarted && ev.Decode(&tr) == nil && tr.Title == title {
			out = append(out, tr.Midway)
		}
	}
	return out
}

// A track paused twice is three parts, each held for Keep anyway as its
// take ends; the next one held lets the one before it go, as any take
// held does, so only the last can be kept. The parts after the first
// start mid-way.
func TestOnlyTheLastPartOfAPausedTrackCanBeKept(t *testing.T) {
	tl := loadTimeline(t, "two-pauses")
	s := newScenario(t, tl, nil)
	// The last part is kept as soon as it is held: Straight Through, saved
	// next, would let it go.
	var kept atomic.Bool
	s.events.onEvent = func(ev proto.Event) {
		var k proto.TrackKeepableEvent
		if ev.Method != proto.EventTrackKeepable || ev.Decode(&k) != nil || !k.Keepable {
			return
		}
		if ids := idsOf(s, "Stop and Go"); len(ids) == 3 && k.ID == ids[2] && kept.CompareAndSwap(false, true) {
			if err := s.core.Keep(ids[0]); err == nil {
				t.Error("kept the first part, let go")
			}
			if err := s.core.Keep(k.ID); err != nil {
				t.Errorf("keep: %v", err)
			}
		}
	}
	s.run(t, tl)
	ids := idsOf(s, "Stop and Go")
	if len(ids) != 3 {
		t.Fatalf("Stop and Go has takes %v, want three parts", ids)
	}
	if got := midwayOf(s, "Stop and Go"); !slices.Equal(got, []bool{false, true, true}) {
		t.Errorf("mid-way %v, want the parts after the first", got)
	}
	for i, id := range ids[:2] {
		if got := keepableOf(s, id); !slices.Equal(got, []bool{true, false}) {
			t.Errorf("part %d keepable %v, want held, then let go", i+1, got)
		}
	}
	if f := finished(t, s, ids[2]); !f.Partial || !strings.HasSuffix(f.Path, "Stop and Go (partial).wav") {
		t.Errorf("kept %+v, want Stop and Go (partial)", f)
	}
}

// Record from start, while a part recorded mid-way plays, has the player go
// back to the track's start, whether it says so as the track started over
// or as a move along the track bar: the part ends there, held, and the
// track is recorded whole from its start.
func TestRecordFromStartDuringAPartRecordsTheTrackWhole(t *testing.T) {
	a := info("/x/a", "A", 10000)
	for name, back := range map[string]meta.Event{
		"started over": {Kind: meta.TrackChanged, Track: a, PositionMs: 0, Restart: true},
		"moved to 0":   {Kind: meta.Seeked, Track: a, PositionMs: 0},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, nil, endOnStop)
			r.status(meta.Playing)
			r.track(a, 0)
			r.quiet(500)
			r.sound(1, 3000)
			r.status(meta.Paused)
			r.quiet(1000)
			r.status(meta.Playing)
			r.sound(1, 2000)
			r.send(back)
			r.rewind(1)
			r.sound(1, 10000)
			r.quiet(500)
			r.status(meta.Stopped)
			out := r.result(t.Name())
			jobs := strings.Split(jobOf(r, "A"), "\n")
			if len(jobs) != 3 {
				t.Fatalf("A has takes\n%s\nwant two parts and a whole take\n%s", strings.Join(jobs, "\n"), out)
			}
			for i, j := range jobs[:2] {
				if !strings.HasSuffix(j, " partial") && !strings.Contains(j, " rejected=") {
					t.Errorf("part %d is saved: %s", i+1, j)
				}
			}
			last := jobs[2]
			m := regexp.MustCompile(`played=(\d+)`).FindStringSubmatch(last)
			if strings.HasSuffix(last, " partial") || strings.Contains(last, " rejected=") || m == nil || r.f.MsFromFrames(atoi(m[1])) < 9900 {
				t.Errorf("the take from the start is not whole: %s\n%s", last, out)
			}
			if !strings.Contains(out, " midway") {
				t.Errorf("no part said mid-way:\n%s", out)
			}
		})
	}
}

// A paused advert is still one advert, skipped once: no part is made of
// it, and nothing of it is held.
func TestAPausedAdvertIsOneAdvert(t *testing.T) {
	ad := meta.TrackInfo{ID: "/x/ad/1", Title: "Sponsored", Artists: []string{"Sponsor"}, LengthMs: 6000}
	r := newRig(t, nil, endOnStop)
	r.status(meta.Playing)
	r.track(info("/x/a", "A", 3000), 0)
	r.quiet(500)
	r.sound(1, 3000)
	r.track(ad, 0)
	r.sound(9, 2000)
	r.status(meta.Paused)
	r.quiet(1000)
	r.status(meta.Playing)
	r.sound(9, 4000)
	r.track(trackB, 0)
	r.sound(2, 3000)
	r.quiet(1500)
	r.status(meta.Stopped)
	out := r.result(t.Name())
	if n := strings.Count(out, `"Sponsored" artist=`); n != 1 {
		t.Errorf("the advert started %d times, want once:\n%s", n, out)
	}
	if !strings.Contains(out, ", 1 ads,") || jobOf(r, "Sponsored") != "" {
		t.Errorf("the advert is not one advert, skipped:\n%s", out)
	}
}
