package meta

import (
	"bufio"
	"os"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// captureRead is one change Spotify published to Windows' media session,
// as smtcwatch recorded it: seen at seen, reporting position as of updated.
type captureRead struct {
	seen time.Time
	s    smtcSession
}

var captureLine = regexp.MustCompile(`^(\S+)\s+RAW\s+status=(\S+)\s+position=\s*(\d+) ms\s+updated=(\S+)\s+length=\s*(\d+) ms\s+title="(.*)"$`)

func loadCapture(t *testing.T, path string) []captureRead {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	day := time.Date(2026, 12, 14, 0, 0, 0, 0, time.UTC)
	clock := func(s string) time.Time {
		c, err := time.Parse("15:04:05.000", s)
		if err != nil {
			t.Fatal(err)
		}
		return day.Add(time.Duration(c.Hour())*time.Hour + time.Duration(c.Minute())*time.Minute + time.Duration(c.Second())*time.Second + time.Duration(c.Nanosecond()))
	}
	var out []captureRead
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		m := captureLine.FindStringSubmatch(sc.Text())
		if m == nil {
			t.Fatalf("unreadable capture line %q", sc.Text())
		}
		pos, _ := strconv.Atoi(m[3])
		length, _ := strconv.Atoi(m[5])
		out = append(out, captureRead{seen: clock(m[1]), s: smtcSession{
			Status: m[2], Position: time.Duration(pos) * time.Millisecond, Updated: clock(m[4]),
			Length: time.Duration(length) * time.Millisecond, Title: m[6], Artist: "Raffi", Album: "Album",
		}})
	}
	return out
}

// Spotify on Windows, recorded: a playlist started from a paused track,
// whose first song plays twice in a row, then the next one, then a pause.
// Spotify reports its status up to 10 s late and its position every 4.5 s,
// and names each song before its position and length. None of it is a
// seek; the second play of the first song is a restart, at its end.
func TestSMTCSpotifyCapture(t *testing.T) {
	reads := loadCapture(t, "testdata/smtc-spotify-capture.txt")
	var p smtcPoller
	k := &pollTracker{unit: "ms"}
	type seen struct {
		at time.Time
		ev Event
	}
	var got []seen
	i := 0
	for now := reads[0].seen; now.Before(reads[len(reads)-1].seen.Add(time.Second)); now = now.Add(250 * time.Millisecond) {
		for i+1 < len(reads) && !reads[i+1].seen.After(now) {
			i++
		}
		s := reads[i].s
		api := &fakeSMTC{reads: []fakeRead{{s: &s}}}
		for _, ev := range k.next(p.poll(api, []string{"spotify"}, now)) {
			got = append(got, seen{now, ev})
		}
	}
	restarts := 0
	for _, g := range got {
		t.Logf("%s %v %q length=%d pos=%d restart=%v", g.at.Format("15:04:05.000"), g.ev.Kind, g.ev.Track.Title, g.ev.Track.LengthMs, g.ev.PositionMs, g.ev.Restart)
		switch {
		case g.ev.Kind == Seeked:
			t.Errorf("%s: a seek at %d ms; the track bar never moved", g.at.Format("15:04:05.000"), g.ev.PositionMs)
		case g.ev.Kind == TrackChanged && g.ev.Restart:
			restarts++
			if g.ev.Track.Title != "Shake My Sillies Out" || g.at.Before(reads[0].seen.Add(70*time.Second)) {
				t.Errorf("%s: restart of %q", g.at.Format("15:04:05.000"), g.ev.Track.Title)
			}
		}
	}
	if restarts != 1 {
		t.Errorf("%d restarts, want 1: the first song's second play", restarts)
	}
}
