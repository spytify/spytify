package meta

import (
	"fmt"
	"testing"
	"time"
)

// reports builds a player's dated reports, each seen 500 ms after it is
// dated.
type reports struct {
	at    time.Duration
	reads []sessionRead
}

func (r *reports) add(gap time.Duration, status string, posMs, lengthMs int64) {
	r.at += gap
	updated := captureDay.Add(12*time.Hour + r.at)
	r.reads = append(r.reads, sessionRead{seen: updated.Add(500 * time.Millisecond), s: smtcSession{
		Status: status, Position: time.Duration(posMs) * time.Millisecond, Updated: updated,
		Length: time.Duration(lengthMs) * time.Millisecond, Title: "Song A", Artist: "Artist", Album: "Album",
	}})
}

// reportEvery is how often the player of #963 reports its position.
const reportEvery = 4500 * time.Millisecond

// seeksAndRestarts replays the reads every 100 and 250 ms, from every
// phase, and calls check with the Seeked events and the restarts of each
// replay.
func seeksAndRestarts(t *testing.T, reads []sessionRead, check func(where string, seeks, restarts int)) {
	t.Helper()
	for _, step := range []time.Duration{100 * time.Millisecond, 250 * time.Millisecond} {
		for phase := time.Duration(0); phase < step; phase += 25 * time.Millisecond {
			seeks, restarts := 0, 0
			for _, g := range replaySession(reads, step, phase) {
				switch {
				case g.ev.Kind == Seeked:
					seeks++
				case g.ev.Kind == TrackChanged && g.ev.Restart:
					restarts++
				}
			}
			check(fmt.Sprintf("every %v from +%v", step, phase), seeks, restarts)
		}
	}
}

// A real move of the track bar is still a seek when judged report against
// report, playing or paused, forward or back.
func TestADatedReportThatJumpsIsASeek(t *testing.T) {
	const length = 200000
	for name, build := range map[string]func(r *reports){
		"forward while playing": func(r *reports) {
			for k := int64(0); k < 9; k++ {
				pos := 10000 + k*4500
				if k >= 4 {
					pos += 30000
				}
				r.add(reportEvery, "playing", pos, length)
			}
		},
		"back while playing": func(r *reports) {
			for k := int64(0); k < 9; k++ {
				pos := 30000 + k*4500
				if k >= 4 {
					pos -= 20000
				}
				r.add(reportEvery, "playing", pos, length)
			}
		},
		"forward while paused": func(r *reports) {
			for k := 0; k < 9; k++ {
				pos := int64(50000)
				if k >= 4 {
					pos = 80000
				}
				r.add(reportEvery, "paused", pos, length)
			}
		},
	} {
		var r reports
		build(&r)
		seeksAndRestarts(t, r.reads, func(where string, seeks, restarts int) {
			if seeks != 1 || restarts != 0 {
				t.Errorf("%s, %s: %d seeks and %d restarts, want 1 seek", name, where, seeks, restarts)
			}
		})
	}
}

// A pause the player's status tells 9 s late is no seek: the reports stop
// moving while the status still says playing (#963).
func TestAPauseToldLateIsNoSeek(t *testing.T) {
	var r reports
	for k := int64(0); k < 4; k++ {
		r.add(reportEvery, "playing", 10000+k*4500, 200000)
	}
	for k := 0; k < 5; k++ {
		status := "playing"
		if k >= 2 {
			status = "paused"
		}
		r.add(reportEvery, status, 10000+3*4500+1000, 200000)
	}
	seeksAndRestarts(t, r.reads, func(where string, seeks, restarts int) {
		if seeks != 0 || restarts != 0 {
			t.Errorf("%s: %d seeks and %d restarts, want none", where, seeks, restarts)
		}
	})
}

// The same song twice in a row is a restart wherever the player's first
// report of the second play falls before its next one, 4.5 s on: 0.4, 1.5
// and 2.9 s in recordings (#963).
func TestARepeatIsARestartWhereverItsFirstReportFalls(t *testing.T) {
	const length = 60000
	for _, first := range []int64{400, 1500, 2900, 3500, 4400} {
		var r reports
		pos := int64(30000)
		for ; pos <= length; pos += 4500 {
			r.add(reportEvery, "playing", pos, length)
		}
		last := pos - 4500
		r.add(time.Duration(length-last+300+first)*time.Millisecond, "playing", first, length)
		for k := int64(1); k < 4; k++ {
			r.add(reportEvery, "playing", first+k*4500, length)
		}
		seeksAndRestarts(t, r.reads, func(where string, seeks, restarts int) {
			if seeks != 0 || restarts != 1 {
				t.Errorf("first report at %d ms, %s: %d seeks and %d restarts, want 1 restart", first, where, seeks, restarts)
			}
		})
	}
}

// An item played on from its start is no restart, however short: under 8 s
// it is within 3 s of its end and 5 s of its start at once, which is not a
// repeat until its position falls back. The player tells the item's
// timeline 150 ms before its title, then its position every 4.5 s.
func TestAnItemPlayedOnFromItsStartIsNoRestart(t *testing.T) {
	ms := func(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
	t0 := captureDay.Add(12 * time.Hour)
	read := func(at int64, title string, lengthMs, posMs, updatedMs int64) sessionRead {
		return sessionRead{seen: t0.Add(ms(at)), s: smtcSession{
			Status: "playing", Position: ms(posMs), Updated: t0.Add(ms(updatedMs)),
			Length: ms(lengthMs), Title: title, Artist: "Artist", Album: "Album",
		}}
	}
	for _, length := range []int64{4000, 6000, 7900, 8100, 30000, 180000} {
		for _, first := range []int64{500, 1476, 1967, 2500, 3500, 4400} {
			if first >= length {
				continue
			}
			// Song A plays to its end, then Song B from its start.
			rs := []sessionRead{
				read(0, "Song A", 28000, 20000, 0),
				read(4500, "Song A", 28000, 24500, 4500),
				read(8000, "Song A", length, 0, 8000),
				read(8150, "Song B", length, 0, 8000),
			}
			for at := first; at < length; at += 4500 {
				rs = append(rs, read(8000+at, "Song B", length, at, 8000+at))
			}
			var failed []string
			seeksAndRestarts(t, rs, func(where string, seeks, restarts int) {
				if seeks != 0 || restarts != 0 {
					failed = append(failed, fmt.Sprintf("%s: %d seeks and %d restarts", where, seeks, restarts))
				}
			})
			if len(failed) > 0 {
				t.Errorf("Song B of %d ms, first reported %d ms in: %d replays, such as %s; want none", length, first, len(failed), failed[0])
			}
		}
	}
}

// A short item played again is a restart, as a long one: its position
// falls back by about its length.
func TestAShortItemPlayedAgainIsARestart(t *testing.T) {
	ms := func(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
	t0 := captureDay.Add(12 * time.Hour)
	for _, length := range []int64{2000, 4000, 6000, 7900} {
		for _, first := range []int64{0, 400, 1476, 3500} {
			if first >= length {
				continue
			}
			var rs []sessionRead
			add := func(at, posMs int64) {
				rs = append(rs, sessionRead{seen: t0.Add(ms(at)), s: smtcSession{
					Status: "playing", Position: ms(posMs), Updated: t0.Add(ms(at)),
					Length: ms(length), Title: "Song A", Artist: "Artist", Album: "Album",
				}})
			}
			for pos := int64(0); pos < length; pos += 4500 {
				add(pos, pos)
			}
			// Played again: told first ms into its second play.
			for pos := first; pos < length; pos += 4500 {
				add(length+300+pos, pos)
			}
			seeksAndRestarts(t, rs, func(where string, seeks, restarts int) {
				if seeks != 0 || restarts != 1 {
					t.Errorf("%d ms, played again and told %d ms in, %s: %d seeks and %d restarts, want 1 restart", length, first, where, seeks, restarts)
				}
			})
		}
	}
}

// A track paused when the session starts, already a few hundred ms in, is
// not recorded: the session waits for the next track. Played again from
// its start in the player's window, it is a restart, however little it had
// played, and is recorded (#812). Paused and played on, it is neither a
// restart nor a seek.
func TestATrackPlayedAgainFromItsStartIsARestart(t *testing.T) {
	ms := func(v int64) time.Duration { return time.Duration(v) * time.Millisecond }
	for _, from := range []int64{400, 980, 1900, 2500, 2990, 3200, 5885} {
		for _, c := range []struct {
			name     string
			restarts int
			then     func(read func(at int64, status string, pos int64) sessionRead) []sessionRead
		}{
			{"back to the start while paused, then played", 1, func(read func(int64, string, int64) sessionRead) []sessionRead {
				return []sessionRead{read(3000, "paused", 0), read(4000, "playing", 0), read(6000, "playing", 2000)}
			}},
			{"back to the start and playing", 1, func(read func(int64, string, int64) sessionRead) []sessionRead {
				return []sessionRead{read(3000, "playing", 0), read(6000, "playing", 3000)}
			}},
			{"told only once playing from the start", 1, func(read func(int64, string, int64) sessionRead) []sessionRead {
				return []sessionRead{read(4000, "playing", 30), read(6000, "playing", 2030)}
			}},
			{"played on", 0, func(read func(int64, string, int64) sessionRead) []sessionRead {
				return []sessionRead{read(4000, "playing", from), read(6000, "playing", from+2000)}
			}},
		} {
			t0 := captureDay.Add(12 * time.Hour)
			read := func(at int64, status string, pos int64) sessionRead {
				return sessionRead{seen: t0.Add(ms(at)), s: smtcSession{
					Status: status, Position: ms(pos), Updated: t0.Add(ms(at)),
					Length: ms(88000), Title: "Song A", Artist: "Artist", Album: "Album",
				}}
			}
			start := sessionRead{seen: t0, s: smtcSession{
				Status: "paused", Position: ms(from), Updated: t0.Add(-5 * time.Second),
				Length: ms(88000), Title: "Song A", Artist: "Artist", Album: "Album",
			}}
			rs := append([]sessionRead{start, read(2000, "paused", from)}, c.then(read)...)
			seeksAndRestarts(t, rs, func(where string, seeks, restarts int) {
				if seeks != 0 || restarts != c.restarts {
					t.Errorf("paused at %d ms, %s, %s: %d seeks and %d restarts, want %d restarts", from, c.name, where, seeks, restarts, c.restarts)
				}
			})
		}
	}
}
