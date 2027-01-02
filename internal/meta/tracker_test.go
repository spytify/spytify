package meta

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"
	"time"
)

// trackerT0 is the clock's start in the tracker's tables.
var trackerT0 = time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)

// trackerPoll reads one poll of a table:
//
//	<at> <state> <position> <item> [rep=<at>@<position>] [vol=<volume>]
//
// at is when the poll is read, in ms after trackerT0, or - for no time;
// state is playing, paused, stopped, or gone for a player not running,
// which then has nothing more; position is in seconds, as players give
// it, or - for none; item is <title>/<length in ms>, with #<cover> for a
// cover, an empty title or length for none, or - for no item loaded; rep is
// a dated report, made at <at> ms, of <position> seconds; volume is from 0
// to 100.
func trackerPoll(t *testing.T, s string) playerPoll {
	t.Helper()
	ms := func(v string) time.Time {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			t.Fatalf("poll %q: %v", s, err)
		}
		return trackerT0.Add(time.Duration(n) * time.Millisecond)
	}
	secs := func(v string) float64 {
		f, err := strconv.ParseFloat(v, 64)
		if err != nil {
			t.Fatalf("poll %q: %v", s, err)
		}
		return f
	}
	f := strings.Fields(s)
	var p playerPoll
	if f[0] != "-" {
		p.at = ms(f[0])
	}
	if f[1] == "gone" {
		if len(f) != 2 {
			t.Fatalf("poll %q: a player gone says nothing more", s)
		}
		return p
	}
	if len(f) < 4 {
		t.Fatalf("poll %q: too short", s)
	}
	p.Running, p.State = true, f[1]
	if f[2] != "-" {
		pos := secs(f[2])
		p.Position = &pos
	}
	if f[3] != "-" {
		item, cover, _ := strings.Cut(f[3], "#")
		title, length, ok := strings.Cut(item, "/")
		if !ok {
			t.Fatalf("poll %q: item %q has no /", s, f[3])
		}
		p.Track = &polledTrack{Name: title}
		if length != "" {
			d := secs(length)
			p.Track.Duration = &d
		}
		if cover != "" {
			p.Track.ArtworkURL = "https://img.example/" + cover
		}
	}
	for _, opt := range f[4:] {
		switch k, v, _ := strings.Cut(opt, "="); k {
		case "rep":
			at, pos, _ := strings.Cut(v, "@")
			p.reported = ms(at)
			p.reportPos = time.Duration(math.Round(secs(pos)*1000)) * time.Millisecond
		case "vol":
			vol := secs(v)
			p.Volume = &vol
		default:
			t.Fatalf("poll %q: unknown %q", s, opt)
		}
	}
	return p
}

// tracked writes events as the tables read them: "track <title>:<length>@<position>",
// "restart" for a track started over, "seek <title>@<position>",
// "<status>@<position>", "gone", "appeared", "volume <v>"; - is an item
// with no title.
func tracked(evs []Event) string {
	var out []string
	for _, e := range evs {
		title := e.Track.Title
		if title == "" {
			title = "-"
		}
		switch e.Kind {
		case TrackChanged:
			w := "track"
			if e.Restart {
				w = "restart"
			}
			out = append(out, fmt.Sprintf("%s %s:%d@%d", w, title, e.Track.LengthMs, e.PositionMs))
		case StatusChanged:
			out = append(out, fmt.Sprintf("%s@%d", e.Status, e.PositionMs))
		case Seeked:
			out = append(out, fmt.Sprintf("seek %s@%d", title, e.PositionMs))
		case PlayerGone:
			out = append(out, "gone")
		case PlayerAppeared:
			out = append(out, "appeared")
		case VolumeChanged:
			out = append(out, fmt.Sprintf("volume %g", e.Volume))
		default:
			out = append(out, fmt.Sprintf("%+v", e))
		}
	}
	return strings.Join(out, ", ")
}

// replayTracker runs steps through a fresh tracker, with lengths in ms, and
// checks the events of each: "<poll> => <events>", or "arm <at>" to arm the
// restart Spytify asks for at <at> ms.
func replayTracker(t *testing.T, name string, steps []string) {
	t.Helper()
	k := &pollTracker{unit: "ms", ask: &restartAsk{}}
	for i, s := range steps {
		if at, ok := strings.CutPrefix(s, "arm "); ok {
			n, err := strconv.Atoi(at)
			if err != nil {
				t.Fatalf("%s: %q: %v", name, s, err)
			}
			k.ask.arm(trackerT0.Add(time.Duration(n) * time.Millisecond))
			continue
		}
		in, want, ok := strings.Cut(s, "=>")
		if !ok {
			t.Fatalf("%s: step %q has no =>", name, s)
		}
		if got := tracked(k.next(trackerPoll(t, in))); got != strings.TrimSpace(want) {
			t.Errorf("%s, step %d (%s): %q, want %q", name, i+1, strings.TrimSpace(in), got, strings.TrimSpace(want))
		}
	}
}

// Every rule of the tracker, in its order, input by input, as it is: the
// tracker turns the player's polls into what changed. The first poll keeps
// its position's time, its report's date and its status, as every other
// poll does, so the second is measured against it (#1106).
func TestTheTrackersRules(t *testing.T) {
	// Item A, 200 s long, 100 s in, dated, then undated.
	aDated := []string{
		"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
		"250 playing 100.25 A/200000 rep=0@100 => ",
	}
	aUndated := []string{
		"0 playing 100 A/200000 => track A:200000@100000, Playing@100000",
		"250 playing 100.25 A/200000 => ",
	}
	with := func(head []string, steps ...string) []string { return append(append([]string(nil), head...), steps...) }
	for _, c := range []struct {
		name  string
		steps []string
	}{
		// The first poll.
		{"the first poll of a player not running", []string{
			"0 gone => track -:0@-1, Stopped@-1",
			// Stopped is said once, as after a player gone mid-watch.
			"250 stopped - - => appeared",
		}},
		{"the first poll gives the item, the status and the volume", []string{
			"0 playing 12.5 A/200000 vol=40 => track A:200000@12500, Playing@12500, volume 0.4",
		}},
		{"the first poll with no position", []string{
			"0 paused - A/200000 => track A:200000@-1, Paused@-1",
		}},
		{"a position rounds to the millisecond", []string{
			"0 playing 0.0006 A/200000 => track A:200000@1, Playing@1",
		}},
		{"a jump between the first two polls: a seek", []string{
			"0 playing 10 A/200000 => track A:200000@10000, Playing@10000",
			"250 playing 90 A/200000 => seek A@90000",
			"500 playing 90.25 A/200000 => ",
		}},
		{"the first two polls 2 s ahead of the clock", []string{
			"0 playing 10 A/200000 => track A:200000@10000, Playing@10000",
			"250 playing 12.25 A/200000 => ",
		}},
		{"the first poll's report measures the next", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 40 A/200000 rep=4500@40 => seek A@40000",
		}},

		// The player gone and back.
		{"the player gone and back", []string{
			"0 playing 1 A/200000 vol=40 => track A:200000@1000, Playing@1000, volume 0.4",
			"250 gone => gone",
			"500 gone => ",
			"750 playing 1.5 A/200000 vol=40 => appeared, track A:200000@1500, Playing@1500, volume 0.4",
			"1000 gone => gone",
			"1250 stopped - - => appeared",
		}},

		// Dated and fresh reports.
		{"the first poll's report seen again is not fresh", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			// The same report's date with another position: made up.
			"250 playing 30 A/200000 rep=0@30 => ",
		}},
		{"a report seen again is not fresh", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"250 playing 10.25 A/200000 rep=0@10 => ",
			// The same report's date with another position: made up.
			"500 playing 30 A/200000 rep=0@30 => ",
			"4500 playing 34 A/200000 => ",
			"9000 playing 50 A/200000 rep=0@50 => ",
		}},
		{"a report is measured against the last fresh one", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"250 playing 10.25 A/200000 rep=0@10 => ",
			"500 playing 30 A/200000 rep=0@30 => ",
			"4500 playing 34.5 A/200000 rep=4500@34.5 => seek A@34500",
		}},
		{"an undated poll after a dated one is not fresh", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			"250 playing 58.25 A/60000 rep=0@58 => ",
			"500 playing 2 A/60000 => seek A@2000",
		}},

		// The next item's timeline before its title.
		{"the title on the next read: the next item", []string{
			"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
			"250 playing 0.3 A/180000 rep=200@0.25 => ",
			"500 playing 0.55 B/180000 rep=200@0.25 => track B:180000@550",
		}},
		{"no title within 250 ms, from further on: a restart", []string{
			"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
			"250 playing 0.3 A/180000 rep=200@0.25 => ",
			"499 playing 0.549 A/180000 rep=200@0.25 => ",
			"500 playing 0.55 A/180000 rep=200@0.25 => restart A:180000@550",
		}},
		{"no title within 250 ms, from 3 s in: the length told again", []string{
			"0 playing 2.75 A/200000 rep=0@2.75 => track A:200000@2750, Playing@2750",
			"250 playing 3 A/200000 => ",
			"500 playing 0.3 A/180000 rep=450@0.25 => ",
			"750 playing 0.55 A/180000 rep=450@0.25 => track A:180000@550",
		}},
		{"no title within 250 ms, from just over 3 s in: a restart", []string{
			"0 playing 2.75 A/200000 rep=0@2.75 => track A:200000@2750, Playing@2750",
			"250 playing 3.001 A/200000 => ",
			"500 playing 0.3 A/180000 rep=450@0.25 => ",
			"750 playing 0.55 A/180000 rep=450@0.25 => restart A:180000@550",
		}},
		{"an undated poll ends the wait", []string{
			"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
			"250 playing 0.3 A/180000 rep=200@0.25 => ",
			"500 playing 0.55 A/180000 => track A:180000@550",
		}},
		{"an item with no title changes length: no wait", []string{
			"0 playing 100 /200000 rep=0@100 => track -:200000@100000, Playing@100000",
			"250 playing 0.3 /180000 rep=200@0.25 => track -:180000@300",
		}},
		{"a timeline with no length: no wait", []string{
			"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
			"250 playing 0.3 A/ rep=200@0.25 => track A:0@300",
		}},
		{"a length after none: no wait", []string{
			"0 playing 100 A/ rep=0@100 => track A:0@100000, Playing@100000",
			"250 playing 0.3 A/180000 rep=200@0.25 => track A:180000@300",
		}},
		{"another length with no new report: no wait", []string{
			"0 playing 0.2 A/200000 rep=0@0.2 => track A:200000@200, Playing@200",
			"250 playing 0.45 A/200000 rep=0@0.2 => ",
			"500 playing 0.7 A/180000 rep=0@0.2 => track A:180000@700",
		}},
		{"another length reported 1.5 s in: no wait", []string{
			"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
			"250 playing 1.75 A/180000 rep=200@1.5 => track A:180000@1750",
		}},
		{"another length reported just under 1.5 s in: a wait", []string{
			"0 playing 100 A/200000 rep=0@100 => track A:200000@100000, Playing@100000",
			"250 playing 1.749 A/180000 rep=200@1.499 => ",
			"500 playing 1.999 A/180000 rep=200@1.499 => restart A:180000@1999",
		}},

		// Another title with the last item's length, at a position that
		// goes on from the last item's. At the last item's end, the next
		// item's title before its timeline: no length until the next
		// report (#962).
		{"the next title before its timeline, at the last item's end", []string{
			"0 playing 197.5 A/200000 rep=0@197.5 => track A:200000@197500, Playing@197500",
			"250 playing 197.75 A/200000 rep=0@197.5 => ",
			"500 playing 198 B/200000 rep=0@197.5 => track B:0@-1",
			"750 playing 198.25 B/200000 rep=0@197.5 => ",
			"1000 playing 0.3 B/180000 rep=950@0.25 => track B:180000@300",
		}},
		{"another title 3 s from the last item's end: the next title", []string{
			"0 playing 196.5 A/200000 rep=0@196.5 => track A:200000@196500, Playing@196500",
			"250 playing 196.75 A/200000 rep=0@196.5 => ",
			"500 playing 197 B/200000 rep=0@196.5 => track B:0@-1",
		}},
		// Before its end, the same item under another name, as an ad the
		// player renamed to the next track's title (#1132): nothing is
		// told, and the last item keeps the name told. An item of its own
		// comes with its own timeline.
		{"another title just over 3 s from the last item's end: a rename", []string{
			"0 playing 196.499 A/200000 rep=0@196.499 => track A:200000@196499, Playing@196499",
			"250 playing 196.749 A/200000 rep=0@196.499 => ",
			"500 playing 196.999 B/200000 rep=0@196.499 => ",
		}},
		{"another title before the last item's end: a rename, until a timeline of its own", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"750 playing 100.75 B/200000 rep=0@100 => ",
			"1000 playing 0.3 B/180000 rep=950@0.25 => track B:180000@300",
		)},
		{"a renamed item keeps the name told: its cover, its pause and its reports tell nothing", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"750 playing 100.75 B/200000#b rep=0@100 => ",
			"4500 playing 104.5 B/200000#b rep=4500@104.5 => ",
			"5000 paused 104.5 B/200000#b rep=4500@104.5 => Paused@104500",
			"9000 paused 104.5 B/200000#b rep=9000@104.5 => ",
			"9250 playing 104.75 B/200000#b rep=9000@104.5 => Playing@104750",
			"9500 playing 0.2 C/180000 rep=9450@0.15 => track C:180000@200",
		)},
		// Reported under its new name, the renamed item is the same one to
		// its end, where a title that just came is the next item's.
		{"a renamed item reported under its new name is the same one at its end", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"4500 playing 104.5 B/200000 rep=4500@104.5 => ",
			"92500 playing 192.5 B/200000 rep=92500@192.5 => ",
			"97500 playing 197.5 B/200000 rep=92500@192.5 => ",
			"100250 playing 0.2 C/180000 rep=100200@0.15 => track C:180000@200",
		)},
		// The next item's length first, under the name the player reported
		// the renamed item under: its title is waited for, as after the
		// told one.
		{"after a rename, the next length under the new name, then the told title: a restart", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"4500 playing 104.5 B/200000 rep=4500@104.5 => ",
			"5000 playing 0.2 B/180000 rep=4950@0.15 => ",
			"5250 playing 0.45 A/180000 rep=4950@0.15 => restart A:180000@450",
		)},
		{"after a rename, the next length under the new name, and no other title: that item", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"4500 playing 104.5 B/200000 rep=4500@104.5 => ",
			"5000 playing 0.2 B/180000 rep=4950@0.15 => ",
			"5250 playing 0.45 B/180000 rep=4950@0.15 => restart B:180000@450",
		)},
		{"renamed at its end before any report under the new name: the next title", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"97500 playing 197.5 B/200000 rep=0@100 => track B:0@-1",
		)},
		{"after a rename, the told title at another length from its start: a restart 250 ms later", with(aDated,
			"500 playing 100.5 B/200000 rep=0@100 => ",
			"750 playing 0.2 A/180000 rep=700@0.15 => ",
			"1000 playing 0.45 A/180000 rep=700@0.15 => restart A:180000@450",
		)},
		{"another title with no position: the next title", with(aDated,
			"500 playing - B/200000 rep=0@100 => track B:200000@-1",
		)},
		{"the next title, undated", with(aUndated,
			"500 playing 100.5 B/200000 => track B:200000@100500",
		)},
		{"the next item with no title", with(aDated,
			"500 playing 100.5 /200000 rep=0@100 => track -:200000@100500",
		)},
		{"the next title after an item with none", []string{
			"0 playing 100 /200000 rep=0@100 => track -:200000@100000, Playing@100000",
			"250 playing 100.25 /200000 rep=0@100 => ",
			"500 playing 100.5 B/200000 rep=0@100 => track B:200000@100500",
		}},
		{"another cover of the same item", with(aDated,
			"500 playing 100.5 A/200000#b rep=0@100 => track A:200000@100500",
		)},
		{"the next title, neither with a length", []string{
			"0 playing 100 A/ rep=0@100 => track A:0@100000, Playing@100000",
			"250 playing 100.25 A/ rep=0@100 => ",
			"500 playing 100.5 B/ rep=0@100 => track B:0@100500",
		}},
		{"the next title with another length", with(aDated,
			"500 playing 100.5 B/180000 rep=0@100 => track B:180000@100500",
		)},
		{"the next title with no position before", []string{
			"0 playing - A/200000 rep=0@100 => track A:200000@-1, Playing@-1",
			"250 playing - A/200000 rep=0@100 => ",
			"500 playing 1.6 B/200000 rep=0@100 => track B:200000@1600",
		}},
		{"another title after a pause at 0: a rename", []string{
			"0 paused 0 A/200000 rep=0@0 => track A:200000@0, Paused@0",
			"250 paused 0 A/200000 rep=0@0 => ",
			"500 paused 1.6 B/200000 rep=0@0 => ",
		}},
		{"another title near the last item's start: a rename", []string{
			"0 playing 0.75 A/200000 rep=0@0.75 => track A:200000@750, Playing@750",
			"250 playing 1 A/200000 rep=0@0.75 => ",
			"500 playing 1.25 B/200000 rep=0@0.75 => ",
		}},
		{"the next title far ahead", with(aDated,
			"500 playing 150 B/200000 rep=0@100 => track B:200000@150000",
		)},
		{"another title 2 s ahead: a rename", with(aDated,
			"500 playing 102.5 B/200000 rep=0@100 => ",
		)},
		{"the next title 2.001 s ahead", with(aDated,
			"500 playing 102.501 B/200000 rep=0@100 => track B:200000@102501",
		)},
		{"the next title far behind", with(aDated,
			"500 playing 50 B/200000 rep=0@100 => track B:200000@50000",
		)},
		{"another title 2 s behind: a rename", with(aDated,
			"500 playing 98.5 B/200000 rep=0@100 => ",
		)},
		{"the next title 2.001 s behind", with(aDated,
			"500 playing 98.499 B/200000 rep=0@100 => track B:200000@98499",
		)},

		// A restart Spytify asked for.
		{"asked while playing: a restart however short", []string{
			"0 playing 2 A/200000 => track A:200000@2000, Playing@2000",
			"250 playing 2.25 A/200000 => ",
			"arm 300",
			"500 playing 0.2 A/200000 => restart A:200000@200",
			"750 playing 0.45 A/200000 => ",
		}},
		{"asked with no item loaded: nothing", []string{
			"0 playing 2 - => track -:0@2000, Playing@2000",
			"250 playing 2.25 - => ",
			"arm 300",
			"500 playing 0.2 - => ",
		}},
		{"asked while paused: nothing", []string{
			"0 paused 2 A/200000 => track A:200000@2000, Paused@2000",
			"250 paused 2 A/200000 => ",
			"arm 300",
			"500 paused 0.2 A/200000 => ",
			"750 playing 0.2 A/200000 => Playing@200",
		}},

		// The same item played again: a dated report back at its start
		// when it was at its end.
		{"a repeat", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			"4500 playing 3.4 A/60000 rep=4000@2.9 => restart A:60000@3400",
			"4750 playing 3.65 A/60000 rep=4000@2.9 => ",
		}},
		{"a repeat of an item with no title", []string{
			"0 playing 58 /60000 rep=0@58 => track -:60000@58000, Playing@58000",
			"4500 playing 3.4 /60000 rep=4000@2.9 => ",
		}},
		{"a repeat of an item with no length", []string{
			"0 playing 30 A/ rep=0@30 => track A:0@30000, Playing@30000",
			"4500 playing 2.5 A/ rep=4000@2 => seek A@2500",
		}},
		{"back at the start, paused", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			"4500 paused 2 A/60000 rep=4000@2 => seek A@2000, Paused@2000",
		}},
		{"back 5 s in", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			"4500 playing 5.5 A/60000 rep=4000@5 => seek A@5500",
		}},
		{"back just under 5 s in", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			"4500 playing 5.499 A/60000 rep=4000@4.999 => restart A:60000@5499",
		}},
		{"a repeat from 3 s before the end", []string{
			"0 playing 57 A/60000 rep=0@57 => track A:60000@57000, Playing@57000",
			"4500 playing 3.4 A/60000 rep=4000@2.9 => restart A:60000@3400",
		}},
		{"back from just over 3 s before the end", []string{
			"0 playing 56.999 A/60000 rep=0@56.999 => track A:60000@56999, Playing@56999",
			"4500 playing 3.4 A/60000 rep=4000@2.9 => seek A@3400",
		}},
		{"a short item 250 ms back", []string{
			"0 playing 3.25 A/6000 rep=0@3.25 => track A:6000@3250, Playing@3250",
			"250 playing 3 A/6000 rep=200@3 => ",
		}},
		{"a short item 251 ms back", []string{
			"0 playing 3.25 A/6000 rep=0@3.25 => track A:6000@3250, Playing@3250",
			"250 playing 2.999 A/6000 rep=200@2.999 => restart A:6000@2999",
		}},
		{"a report back at the start seen again", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			"250 playing 58.25 A/60000 rep=0@58 => ",
			// The same report's date with another position: made up.
			"500 playing 3.4 A/60000 rep=0@2.9 => ",
		}},

		// 0:00 at an item's end: between two items.
		{"0:00 3 s before the end", []string{
			"0 playing 197 A/200000 => track A:200000@197000, Playing@197000",
			"250 playing 0.2 A/200000 => ",
		}},
		{"0:00 just over 3 s before the end: a restart", []string{
			"0 playing 196.999 A/200000 => track A:200000@196999, Playing@196999",
			"250 playing 0.2 A/200000 => restart A:200000@200",
		}},
		{"1.5 s in after the end: a seek", []string{
			"0 playing 199 A/200000 => track A:200000@199000, Playing@199000",
			"250 playing 199.25 A/200000 => ",
			"500 playing 1.5 A/200000 => seek A@1500",
		}},
		{"just under 1.5 s in after the end", []string{
			"0 playing 199 A/200000 => track A:200000@199000, Playing@199000",
			"250 playing 199.25 A/200000 => ",
			"500 playing 1.499 A/200000 => ",
		}},
		{"an item with no length back at its start: a restart", []string{
			"0 playing 100 A/ => track A:0@100000, Playing@100000",
			"250 playing 0.2 A/ => restart A:0@200",
		}},
		{"a report with no position back at the start after the end", []string{
			"0 playing 58 A/60000 rep=0@58 => track A:60000@58000, Playing@58000",
			// A dated report with no position: made up.
			"4500 paused - A/60000 rep=4000@0.2 => restart A:60000@-1, Paused@-1",
		}},

		// A jump back near the start, from over 3 s in.
		{"back to 0", with(aUndated,
			"500 playing 0 A/200000 => restart A:200000@0",
		)},
		{"back to 1.5 s: a seek", with(aUndated,
			"500 playing 1.5 A/200000 => seek A@1500",
		)},
		{"no position, then a jump", with(aUndated,
			"500 playing - A/200000 => ",
			"750 playing 30 A/200000 => seek A@30000",
		)},
		{"a fall of 3 s: the next poll decides", []string{
			"0 playing 3 A/200000 => track A:200000@3000, Playing@3000",
			"250 playing 3.25 A/200000 => ",
			"500 playing 0.25 A/200000 => ",
			"750 playing 0.5 A/200000 => restart A:200000@500",
		}},
		{"an item with no title back near its start", []string{
			"0 playing 100 /200000 => track -:200000@100000, Playing@100000",
			"250 playing 0.2 /200000 => ",
		}},

		// Still playing near the start a poll after a short fall.
		{"a short fall, then no position", []string{
			"0 playing 1 A/200000 => track A:200000@1000, Playing@1000",
			"250 playing 1.25 A/200000 => ",
			"500 playing 0.25 A/200000 => ",
			"750 playing - A/200000 => ",
		}},
		{"a short fall, then 0", []string{
			"0 playing 1 A/200000 => track A:200000@1000, Playing@1000",
			"250 playing 1.25 A/200000 => ",
			"500 playing 0.25 A/200000 => ",
			"750 playing 0 A/200000 => restart A:200000@0",
		}},
		{"a short fall, then 1.5 s", []string{
			"0 playing 1 A/200000 => track A:200000@1000, Playing@1000",
			"250 playing 1.25 A/200000 => ",
			"500 playing 0.25 A/200000 => ",
			"750 playing 1.5 A/200000 => ",
		}},
		{"a short fall, then paused", []string{
			"0 playing 1 A/200000 => track A:200000@1000, Playing@1000",
			"250 playing 1.25 A/200000 => ",
			"500 playing 0.25 A/200000 => ",
			"750 paused 0.25 A/200000 => Paused@250",
		}},

		// A short fall near the start, undated.
		{"a dated short fall: a restart at once", []string{
			"0 playing 1.2 A/200000 rep=0@1.2 => track A:200000@1200, Playing@1200",
			"250 playing 0.2 A/200000 rep=200@0.15 => restart A:200000@200",
		}},
		{"an item with no title paused at 0", []string{
			"0 playing 1.2 /200000 => track -:200000@1200, Playing@1200",
			"250 paused 0 /200000 => Paused@0",
		}},
		{"no position, then a short fall", []string{
			"0 playing 1.2 A/200000 => track A:200000@1200, Playing@1200",
			"250 playing - A/200000 => ",
			"500 playing 0.5 A/200000 => ",
			"750 playing 0.75 A/200000 => restart A:200000@750",
		}},
		{"a short fall to 1.5 s", []string{
			"0 playing 1.8 A/200000 => track A:200000@1800, Playing@1800",
			"250 playing 1.5 A/200000 => ",
			"500 playing 0.2 A/200000 => ",
			"750 playing 0.45 A/200000 => restart A:200000@450",
		}},
		{"a fall of 250 ms", []string{
			"0 playing 1.25 A/200000 => track A:200000@1250, Playing@1250",
			"250 playing 1 A/200000 => ",
			"500 playing 1.25 A/200000 => ",
		}},
		{"paused at 0: a restart at once", []string{
			"0 playing 1.2 A/200000 => track A:200000@1200, Playing@1200",
			"250 paused 0 A/200000 => restart A:200000@0, Paused@0",
		}},
		{"paused short of 0: a pause", []string{
			"0 playing 1.2 A/200000 => track A:200000@1200, Playing@1200",
			"250 paused 0.2 A/200000 => Paused@200",
		}},

		// A fall over 2 s, paused at once: the track bar's.
		{"a fall of 2.001 s, then paused: a seek", []string{
			"0 playing 2.25 A/200000 => track A:200000@2250, Playing@2250",
			"250 playing 0.249 A/200000 => ",
			"500 paused 0.249 A/200000 => seek A@249, Paused@249",
		}},
		{"a fall of 2 s, then paused: a pause", []string{
			"0 playing 2.25 A/200000 => track A:200000@2250, Playing@2250",
			"250 playing 0.25 A/200000 => ",
			"500 paused 0.25 A/200000 => Paused@250",
		}},

		// A dated report measured against the last one.
		{"a report back to 1.5 s: a seek", []string{
			"0 playing 30 A/200000 rep=0@30 => track A:200000@30000, Playing@30000",
			"4500 playing 2 A/200000 rep=4000@1.5 => seek A@2000",
		}},
		{"a report 250 ms back near the start", []string{
			"0 playing 1.25 A/200000 rep=0@1.25 => track A:200000@1250, Playing@1250",
			"250 playing 1 A/200000 rep=200@1 => ",
		}},
		{"a report 251 ms back near the start: a restart", []string{
			"0 playing 1.25 A/200000 rep=0@1.25 => track A:200000@1250, Playing@1250",
			"250 playing 0.999 A/200000 rep=200@0.999 => restart A:200000@999",
		}},
		{"a report 2 s further than the clock", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 16.5 A/200000 rep=4500@16.5 => ",
		}},
		{"a report 2.001 s further than the clock: a seek", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 16.501 A/200000 rep=4500@16.501 => seek A@16501",
		}},
		{"a report 2 s behind the clock", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 12.5 A/200000 rep=4500@12.5 => ",
		}},
		{"a report 2.001 s behind the clock: a seek", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 12.499 A/200000 rep=4500@12.499 => seek A@12499",
		}},
		{"a report 2 s on, 4.5 s later", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 12 A/200000 rep=4500@12 => ",
		}},
		{"a report 2 s back", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 8 A/200000 rep=4500@8 => ",
		}},
		{"a report 2.001 s back: a seek", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"4500 playing 7.999 A/200000 rep=4500@7.999 => seek A@7999",
		}},
		{"the reports of an item with no title", []string{
			"0 playing 10 /200000 rep=0@10 => track -:200000@10000, Playing@10000",
			"4500 playing 50 /200000 rep=4500@50 => ",
		}},
		{"a report after another cover", []string{
			"0 playing 10 A/200000 rep=0@10 => track A:200000@10000, Playing@10000",
			"250 playing 10.25 A/200000#b => track A:200000@10250",
			"4500 playing 50 A/200000#b rep=4500@50 => ",
		}},

		// Undated, the position against the clock.
		{"2 s ahead of the clock", with(aUndated,
			"500 playing 102.5 A/200000 => ",
		)},
		{"2.001 s ahead of the clock: a seek", with(aUndated,
			"500 playing 102.501 A/200000 => seek A@102501",
		)},
		{"2 s behind the clock", with(aUndated,
			"500 playing 98.5 A/200000 => ",
		)},
		{"2.001 s behind the clock: a seek", with(aUndated,
			"500 playing 98.499 A/200000 => seek A@98499",
		)},
		{"an item with no title jumps", []string{
			"0 playing 10 /200000 => track -:200000@10000, Playing@10000",
			"250 playing 10.25 /200000 => ",
			"500 playing 90 /200000 => ",
		}},
		{"back to 0 from 0.2 s, 2 s later: a seek", []string{
			"0 playing 0.2 A/200000 => track A:200000@200, Playing@200",
			"250 playing 0.2 A/200000 => ",
			"2500 playing 0 A/200000 => seek A@0",
		}},
		{"paused at 0, then a jump: a seek", []string{
			"0 paused 0 A/200000 => track A:200000@0, Paused@0",
			"250 paused 0 A/200000 => ",
			"500 paused 90 A/200000 => seek A@90000",
		}},
		{"a poll with no time", with(aUndated,
			"- playing 10.5 A/200000 => ",
		)},
		{"paused, the clock stands", with(aUndated,
			"500 paused 100.5 A/200000 => Paused@100500",
			"5000 paused 100.5 A/200000 => ",
			"5250 paused 130 A/200000 => seek A@130000",
		)},
	} {
		replayTracker(t, c.name, c.steps)
	}
}
