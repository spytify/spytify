package meta

import (
	"bufio"
	"fmt"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
)

// sessionRead is one change of Windows' media session, seen at seen.
type sessionRead struct {
	seen time.Time
	s    smtcSession
}

var sessionLine = regexp.MustCompile(`^(\S+)\s+RAW\s+status=(\S+)\s+position=\s*(\d+) ms\s+updated=(\S+)\s+length=\s*(\d+) ms\s+title="(.*)"$`)

var captureDay = time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

func clockAt(t *testing.T, s string) time.Time {
	t.Helper()
	c, err := time.Parse("15:04:05.000", s)
	if err != nil {
		t.Fatal(err)
	}
	return captureDay.Add(time.Duration(c.Hour())*time.Hour + time.Duration(c.Minute())*time.Minute + time.Duration(c.Second())*time.Second + time.Duration(c.Nanosecond()))
}

// loadSessionReads reads a capture: each line one change of the session,
// as a probe read it every 100 ms.
func loadSessionReads(t *testing.T, path string) []sessionRead {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	var out []sessionRead
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		// Windows checks the test data out with CRLF.
		line := strings.TrimRight(sc.Text(), "\r")
		m := sessionLine.FindStringSubmatch(line)
		if m == nil {
			t.Fatalf("unreadable capture line %q", line)
		}
		pos, _ := strconv.Atoi(m[3])
		length, _ := strconv.Atoi(m[5])
		out = append(out, sessionRead{seen: clockAt(t, m[1]), s: smtcSession{
			Status: m[2], Position: time.Duration(pos) * time.Millisecond, Updated: clockAt(t, m[4]),
			Length: time.Duration(length) * time.Millisecond, Title: m[6], Artist: "Artist", Album: "Album",
		}})
	}
	return out
}

type replayed struct {
	at time.Time
	ev Event
}

// replaySession polls the reads as the Windows watch does, every step from
// the first read plus phase, and returns what the tracker makes of them.
func replaySession(reads []sessionRead, step, phase time.Duration) []replayed {
	var p smtcPoller
	k := &pollTracker{unit: "ms"}
	var got []replayed
	i := 0
	for now := reads[0].seen.Add(phase); now.Before(reads[len(reads)-1].seen.Add(3 * time.Second)); now = now.Add(step) {
		for i+1 < len(reads) && !reads[i+1].seen.After(now) {
			i++
		}
		s := reads[i].s
		for _, ev := range k.next(p.poll(&fakeSMTC{reads: []fakeRead{{s: &s}}}, []string{"player"}, now)) {
			got = append(got, replayed{now, ev})
		}
	}
	return got
}

// The player names an item and reports its timeline (position and length)
// apart, in no fixed order: on this PC the next item's timeline came 120 to
// 250 ms before its title, at 5 of 9 changes. A track is its title and its
// length together: the old title never takes the next item's length, a
// repeat-one is two plays, and nothing else is a restart or a seek (#963).
// On the PC of #963 ("late-status"), the player named the next item 3 to 4
// s before its timeline, reported its position every 4.5 s and its status
// up to 10 s late, and its first song played twice in a row.
func TestTheSessionsTitleAndTimelineArePaired(t *testing.T) {
	for _, c := range []struct {
		name     string
		restarts []string // title@time of each restart
		seeks    []string // times the track bar was moved
	}{
		{"visible", []string{"Runaround Sue@11:33:38.6"}, []string{"11:31:44.3", "11:31:47.9", "11:31:52.8", "11:31:57.6", "11:31:59.0", "11:33:25.0", "11:33:33.9"}},
		{"minimized", nil, nil},
		{"pauses", nil, nil},
		{"late-status", []string{"Shake My Sillies Out@21:16:28.6"}, nil},
	} {
		reads := loadSessionReads(t, "testdata/smtc-order-"+c.name+".txt")
		for _, step := range []time.Duration{100 * time.Millisecond, 250 * time.Millisecond} {
			for phase := time.Duration(0); phase < step; phase += 25 * time.Millisecond {
				where := fmt.Sprintf("%s every %v from +%v", c.name, step, phase)
				lengths := map[string]int64{}
				var restarts []replayed
				seeks := map[string]int{}
				for _, g := range replaySession(reads, step, phase) {
					at := g.at.Format("15:04:05.000")
					switch g.ev.Kind {
					case TrackChanged:
						if g.ev.Restart {
							restarts = append(restarts, g)
						}
						title, n := g.ev.Track.Title, g.ev.Track.LengthMs
						if was, ok := lengths[title]; ok && was != 0 && n != 0 && was != n {
							t.Errorf("%s: %s %q given length %d after %d", where, at, title, n, was)
						}
						if n != 0 {
							lengths[title] = n
						}
					case Seeked:
						moved := ""
						for _, s := range c.seeks {
							if d := g.at.Sub(clockAt(t, s+"00")); d >= 0 && d <= time.Second {
								moved = s
							}
						}
						if moved == "" {
							t.Errorf("%s: %s a seek to %d ms; the track bar was not moved", where, at, g.ev.PositionMs)
						}
						seeks[moved]++
					}
				}
				if len(restarts) != len(c.restarts) {
					t.Errorf("%s: %d restarts %v, want %v", where, len(restarts), restarts, c.restarts)
					continue
				}
				for i, r := range restarts {
					title, when, _ := strings.Cut(c.restarts[i], "@")
					if d := r.at.Sub(clockAt(t, when+"00")); r.ev.Track.Title != title || d < 0 || d > time.Second {
						t.Errorf("%s: restart of %q at %s, want %s", where, r.ev.Track.Title, r.at.Format("15:04:05.000"), c.restarts[i])
					}
				}
				for _, s := range c.seeks {
					if seeks[s] != 1 {
						t.Errorf("%s: the track bar moved at %s gave %d seeks", where, s, seeks[s])
					}
				}
			}
		}
	}
}

// reads builds a capture from lines "seen status position updated length title".
func reads(t *testing.T, lines ...string) []sessionRead {
	t.Helper()
	var out []sessionRead
	for _, l := range lines {
		f := strings.SplitN(l, " ", 6)
		pos, _ := strconv.Atoi(f[2])
		length, _ := strconv.Atoi(f[4])
		out = append(out, sessionRead{seen: clockAt(t, f[0]), s: smtcSession{
			Status: f[1], Position: time.Duration(pos) * time.Millisecond, Updated: clockAt(t, f[3]),
			Length: time.Duration(length) * time.Millisecond, Title: f[5], Artist: "Artist", Album: "Album",
		}})
	}
	return out
}

// Another PC's player named the next item seconds before its timeline,
// whose length was still the last item's (#962): the new title goes out
// with no length, then its own once reported, never the last one's.
func TestATitleBeforeItsTimelineTakesNoLength(t *testing.T) {
	got := replaySession(reads(t,
		"21:17:27.375 playing 58985 21:17:26.284 64547 Song A",
		"21:17:31.875 playing 64206 21:17:31.488 64547 Song A",
		"21:17:31.975 playing 64206 21:17:31.488 64547 Song B",
		"21:17:36.375 playing 2918 21:17:35.299 74787 Song B",
		"21:17:40.875 playing 7425 21:17:39.806 74787 Song B",
	), 250*time.Millisecond, 0)
	var lengths []int64
	for _, g := range got {
		switch {
		case g.ev.Kind == Seeked || g.ev.Restart:
			t.Errorf("%s %+v", g.at.Format("15:04:05.000"), g.ev)
		case g.ev.Kind == TrackChanged && g.ev.Track.Title == "Song B":
			lengths = append(lengths, g.ev.Track.LengthMs)
		}
	}
	if fmt.Sprint(lengths) != "[0 74787]" {
		t.Errorf("Song B's lengths %v, want none then its own", lengths)
	}
}

// The same item back at its start, its first report already 1.5 s in, is
// played again: a restart, not a seek back.
func TestARepeatReportedLateIsARestart(t *testing.T) {
	got := replaySession(reads(t,
		"21:16:19.677 playing 56388 21:16:18.655 64547 Song A",
		"21:16:24.175 playing 61744 21:16:23.986 64547 Song A",
		"21:16:28.675 playing 1526 21:16:28.600 64547 Song A",
		"21:16:33.175 playing 6030 21:16:33.100 64547 Song A",
	), 250*time.Millisecond, 0)
	restarts := 0
	for _, g := range got {
		if g.ev.Kind == Seeked {
			t.Errorf("%s a seek to %d ms", g.at.Format("15:04:05.000"), g.ev.PositionMs)
		}
		if g.ev.Kind == TrackChanged && g.ev.Restart {
			restarts++
		}
	}
	if restarts != 1 {
		t.Errorf("%d restarts, want 1", restarts)
	}
}

// A timeline of another length at the start, under a title that never
// changes, is that title started over once titleWaitMs has passed, not
// before: the title of a next item would have come by then. Near the
// item's start, it is only its length told again.
func TestATimelineWithNoTitleStartsTheTitleOver(t *testing.T) {
	got := replaySession(reads(t,
		"12:00:00.000 playing 100000 12:00:00.000 200000 Song A",
		"12:00:01.000 playing 100 12:00:00.950 180000 Song A",
		"12:00:05.500 playing 4600 12:00:05.450 180000 Song A",
	), 250*time.Millisecond, 0)
	var changes []replayed
	for _, g := range got {
		if g.ev.Kind == TrackChanged || g.ev.Kind == Seeked {
			changes = append(changes, g)
		}
	}
	if len(changes) != 2 || changes[1].ev.Kind != TrackChanged || !changes[1].ev.Restart || changes[1].ev.Track.LengthMs != 180000 {
		t.Fatalf("changes %+v, want the first item then Song A started over at 180000 ms", changes)
	}
	if d := changes[1].at.Sub(clockAt(t, "12:00:01.000")); d < titleWaitMs*time.Millisecond || d > titleWaitMs*time.Millisecond+250*time.Millisecond {
		t.Errorf("started over %v after its timeline, want %d ms", d, titleWaitMs)
	}
}

func TestALengthToldAgainAtTheStartIsNoRestart(t *testing.T) {
	got := replaySession(reads(t,
		"12:00:00.000 playing 200 12:00:00.000 200000 Song A",
		"12:00:01.000 playing 900 12:00:00.950 180000 Song A",
		"12:00:05.500 playing 5400 12:00:05.450 180000 Song A",
	), 250*time.Millisecond, 0)
	var changes []replayed
	for _, g := range got {
		if g.ev.Kind == TrackChanged || g.ev.Kind == Seeked {
			changes = append(changes, g)
		}
	}
	if len(changes) != 2 || changes[1].ev.Kind != TrackChanged || changes[1].ev.Restart || changes[1].ev.Track.LengthMs != 180000 {
		t.Fatalf("changes %+v, want the item then its new length, no restart", changes)
	}
}

// replayCapture reads a capture's reads as the Windows watch read them, at
// each of its lines and between two of them every step, as the poller read
// on while nothing changed, and returns what the watch makes of them.
func replayCapture(t *testing.T, path string, step time.Duration) ([]SessionLine, []replayed) {
	t.Helper()
	var reads []SessionLine
	for _, l := range captureLines(t, path) {
		if l.Kind == LineRead {
			reads = append(reads, l)
		}
	}
	w := NewSessionWatch()
	var got []replayed
	for i, l := range reads {
		for now := l.At; now.Equal(l.At) || (i+1 < len(reads) && now.Before(reads[i+1].At)); now = now.Add(step) {
			for _, ev := range w.Read(now, l.Read()) {
				got = append(got, replayed{now, ev})
			}
		}
	}
	return reads, got
}

// Two ads of the same title in a row, then a track whose length came a
// read before its title, as the player played them on 2027-01-01
// (testdata/timelines/same-title-ads). Each time, a read gave the last
// title another length at 0:00, and only the next read told which it was:
// the second ad, whose title stays, or the track, whose title comes. The
// watch tells each on that next read, not 2 s later: the recorder, told
// 2.3 s late, started the ad's take there and, for a track, lost those
// 2.3 s of it (#1134).
func TestASameTitleAtAnotherLengthIsToldOnTheNextRead(t *testing.T) {
	const step = 250 * time.Millisecond // as the Windows watch reads
	reads, got := replayCapture(t, "../../testdata/timelines/same-title-ads.capture.jsonl", step)
	n := 0
	for i := 1; i+1 < len(reads); i++ {
		l, was := reads[i], reads[i-1]
		if l.Title != was.Title || l.LengthMs == was.LengthMs || l.PositionMs >= restartToMs {
			continue
		}
		n++
		var first *replayed
		for j := range got {
			if got[j].ev.Kind == TrackChanged && !got[j].at.Before(l.At) {
				first = &got[j]
				break
			}
		}
		title, restart := reads[i+1].Title, reads[i+1].Title == l.Title
		switch {
		case first == nil:
			t.Errorf("%s: %q at %d ms, nothing told", l.At.Format("15:04:05.000"), l.Title, l.LengthMs)
		case first.ev.Track.Title != title || first.ev.Track.LengthMs != l.LengthMs || first.ev.Restart != restart:
			t.Errorf("%s: %q at %d ms, told %q at %d ms, restart %v; want %q, restart %v",
				l.At.Format("15:04:05.000"), l.Title, l.LengthMs, first.ev.Track.Title, first.ev.Track.LengthMs, first.ev.Restart, title, restart)
		case first.at.Sub(l.At) > step:
			t.Errorf("%s: %q told %v later, want on the next read", l.At.Format("15:04:05.000"), title, first.at.Sub(l.At))
		}
	}
	if n != 2 {
		t.Errorf("%d reads gave the last title another length at its start, want 2: the second ad, then the track", n)
	}
}
