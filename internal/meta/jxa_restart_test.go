package meta

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestATrackPlayedAgainShortlyInIsARestartOnMacOS replays a capture of the
// macOS player's polls (#1008): a track paused 0.4, 1, 2 and 2.9 s in, then
// played again from its start three ways, then plain playback, pauses,
// seeks and restarts. Every restart is seen once, and a pause, whose
// position falls back about 0.5 s, is none.
func TestATrackPlayedAgainShortlyInIsARestartOnMacOS(t *testing.T) {
	f, err := os.Open("testdata/jxa-restart-short.txt")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	want := map[string]int{
		"N: plain playback 15s":                                1,
		"R1: set position 0 at 41.546001434326s while playing": 1,
		"R2: set position 0 at 8.041000366211s while playing":  1,
		"R3: set position 0 at 8.034999847412s while playing":  1,
		"R4: pause, set position 0, play":                      1,
	}
	for _, n := range []string{"0.4", "1.0", "2.0", "2.9"} {
		// Each case starts the track again from about 4 s in, a restart
		// seen before #1008, then pauses it n s in.
		want["A "+n+": paused "+n+"s in, back to 0 while paused, then play"] = 1
		want["B "+n+": paused "+n+"s in, play, then back to 0"] = 1
		want["C "+n+": paused "+n+"s in, then play track again (as the Web API does)"] = 1
		want["A "+n+": play"] = 1
		want["B "+n+": set position 0"] = 1
		want["C "+n+": play track"] = 1
	}
	// The first case comes from another track: a track change. Paused
	// 223 ms in, under freshStartMs, the session records the track once it
	// plays, so its return to 0 needs no restart.
	want["A 0.4: paused 0.4s in, back to 0 while paused, then play"] = 0
	want["A 0.4: play"] = 0

	k := &pollTracker{}
	start := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
	got := map[string]int{}
	step, steps := "", []string{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<16), 1<<20)
	for sc.Scan() {
		line := strings.TrimRight(sc.Text(), "\r")
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		ms, rest, _ := strings.Cut(line, " ")
		at, err := strconv.Atoi(ms)
		if err != nil {
			t.Fatalf("bad line %q", line)
		}
		if s, ok := strings.CutPrefix(rest, "# "); ok {
			step = s
			steps = append(steps, s)
			continue
		}
		var p playerPoll
		if err := json.Unmarshal([]byte(rest), &p); err != nil {
			t.Fatal(err)
		}
		p.at = start.Add(time.Duration(at) * time.Millisecond)
		for _, e := range k.next(p) {
			if e.Kind == TrackChanged && e.Restart {
				got[step]++
				t.Logf("%6d ms  restart at %d ms  [%s]", at, e.PositionMs, step)
			}
		}
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(steps) != 51 {
		t.Fatalf("the capture has %d steps, want 51", len(steps))
	}
	var bad []string
	for _, s := range steps {
		if got[s] != want[s] {
			bad = append(bad, fmt.Sprintf("%q: %d restarts, want %d", s, got[s], want[s]))
		}
	}
	if len(bad) > 0 {
		t.Fatalf("restarts:\n%s", strings.Join(bad, "\n"))
	}
}

// TestAShortFallNearTheStartIsARestartOnlyOnceItPlaysOn spells out the
// rule the capture above holds the player to.
func TestAShortFallNearTheStartIsARestartOnlyOnceItPlaysOn(t *testing.T) {
	type poll struct {
		state string
		pos   float64
	}
	run := func(polls ...poll) []Event {
		k := &pollTracker{}
		at := time.Date(2026, 12, 23, 18, 0, 0, 0, time.UTC)
		var evs []Event
		for i, q := range polls {
			id, length := "vendor:track:7", 200000.0
			p := playerPoll{Running: true, State: q.state, Position: &q.pos, Track: &polledTrack{ID: &id, Name: "Song", Artist: "A", Duration: &length}}
			p.at = at.Add(time.Duration(i) * 280 * time.Millisecond)
			e := k.next(p)
			if i > 0 {
				evs = append(evs, e...)
			}
		}
		return evs
	}
	restarts := func(evs []Event) (n int) {
		for _, e := range evs {
			if e.Kind == TrackChanged && e.Restart {
				n++
			}
		}
		return n
	}
	cases := []struct {
		name     string
		polls    []poll
		restarts int
	}{
		{"back to 0 while paused 1.1 s in", []poll{{"paused", 1.093}, {"paused", 1.093}, {"paused", 0}, {"playing", 0.464}, {"playing", 0.756}}, 1},
		{"played again from paused 2.9 s in", []poll{{"paused", 2.903}, {"playing", 0.442}, {"playing", 0.713}, {"playing", 0.499}, {"playing", 0.783}}, 1},
		{"back to 0 while playing 1.6 s in", []poll{{"playing", 1.638}, {"playing", 1.921}, {"playing", 2.205}, {"playing", 0.495}, {"playing", 0.778}}, 1},
		{"a pause 1.3 s in told a poll late", []poll{{"playing", 1.024}, {"playing", 1.307}, {"playing", 1.053}, {"paused", 1.053}, {"paused", 1.053}}, 0},
		{"a pause 0.8 s in", []poll{{"playing", 0.498}, {"playing", 0.790}, {"paused", 0.223}, {"paused", 0.223}}, 0},
		{"back by 250 ms or less", []poll{{"playing", 0.654}, {"playing", 0.445}, {"playing", 0.729}}, 0},
	}
	for _, c := range cases {
		if n := restarts(run(c.polls...)); n != c.restarts {
			t.Errorf("%s: %d restarts, want %d", c.name, n, c.restarts)
		}
	}
	// A fall that far, paused at once, is the track bar's: a seek.
	evs := run(poll{"playing", 2.5}, poll{"playing", 2.78}, poll{"playing", 0.4}, poll{"paused", 0.4})
	if restarts(evs) != 0 || len(evs) == 0 || evs[0].Kind != Seeked {
		t.Errorf("a fall of 2.4 s, then paused: %+v, want one seek", evs)
	}
}
