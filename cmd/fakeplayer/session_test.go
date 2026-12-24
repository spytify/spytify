package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

var t0 = time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)

func at(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }

func timeline(pos, length int64) sessionReport {
	return sessionReport{kind: reportTimeline, positionMs: pos, lengthMs: length}
}

func status(s meta.Status) sessionReport { return sessionReport{kind: reportStatus, status: s} }

func display(t meta.TrackInfo) sessionReport { return sessionReport{kind: reportDisplay, track: t} }

var (
	song  = meta.TrackInfo{Title: "One", Artists: []string{"A"}, LengthMs: 60000}
	other = meta.TrackInfo{Title: "Two", Artists: []string{"B"}, LengthMs: 30000}
)

func trackChanged(t meta.TrackInfo) meta.Event {
	return meta.Event{Kind: meta.TrackChanged, Track: t, PositionMs: 0}
}

func statusChanged(s meta.Status) meta.Event {
	return meta.Event{Kind: meta.StatusChanged, Status: s, PositionMs: -1}
}

// step is an event heard at a time, or none, then the reports taken then.
type step struct {
	at   int
	ev   *meta.Event
	want []sessionReport
}

func hear(e meta.Event) *meta.Event { return &e }

func play(t *testing.T, r *reporter, steps []step) {
	t.Helper()
	for i, st := range steps {
		if st.ev != nil {
			r.heard(*st.ev, at(st.at))
		}
		if got := r.take(at(st.at)); !reflect.DeepEqual(got, st.want) {
			t.Fatalf("step %d at %d ms: got %+v, want %+v", i, st.at, got, st.want)
		}
	}
}

func TestTheMediaSessionFollowsThePlayer(t *testing.T) {
	play(t, newReporter(immediateBehavior(), t0), []step{
		{0, hear(meta.Event{Kind: meta.TrackChanged, PositionMs: -1}), []sessionReport{display(meta.TrackInfo{}), timeline(0, 0)}},
		{0, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1}), []sessionReport{timeline(0, 0), status(meta.Stopped)}},
		// The player says it plays, then what.
		{2000, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{2000, hear(trackChanged(song)), []sessionReport{display(song), timeline(0, 60000)}},
		// Paused 5 s in: the position it stopped at comes first.
		{7000, hear(statusChanged(meta.Paused)), []sessionReport{timeline(5000, 60000), status(meta.Paused)}},
		// Paused, the position stays.
		{9000, hear(statusChanged(meta.Playing)), []sessionReport{timeline(5000, 60000), status(meta.Playing)}},
		// A pause the timeline places says where.
		{10000, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Paused, PositionMs: 6100}), []sessionReport{timeline(6100, 60000), status(meta.Paused)}},
		{11000, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: 6100}), []sessionReport{timeline(6100, 60000), status(meta.Playing)}},
		{12000, hear(meta.Event{Kind: meta.Seeked, Track: song, PositionMs: 40000}), []sessionReport{timeline(40000, 60000)}},
		// Started again: only the position moves.
		{13000, hear(meta.Event{Kind: meta.TrackChanged, Track: song, PositionMs: 0, Restart: true}), []sessionReport{timeline(0, 60000)}},
		{14000, hear(trackChanged(other)), []sessionReport{display(other), timeline(0, 30000)}},
		// Never past the item's end.
		{50000, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1}), []sessionReport{timeline(30000, 30000), status(meta.Stopped)}},
		{50000, hear(meta.Event{Kind: meta.TrackChanged, PositionMs: -1}), []sessionReport{display(meta.TrackInfo{}), timeline(0, 0)}},
		{50000, hear(meta.Event{Kind: meta.VolumeChanged, Volume: 0.5, PositionMs: -1}), nil},
	})
}

// The player reports its timeline every 4.5 s, paused or not, on a grid
// that a pause or a new item does not move (smtc-order-pauses.txt).
func TestThePlayerReportsItsTimelineOnAGridOfItsOwn(t *testing.T) {
	b := immediateBehavior()
	b.ReportEveryMs = 4500
	play(t, newReporter(b, t0), []step{
		{1000, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{1000, hear(trackChanged(song)), []sessionReport{display(song), timeline(0, 60000)}},
		{4499, nil, nil},
		{4500, nil, []sessionReport{timeline(3500, 60000)}},
		{6000, hear(statusChanged(meta.Paused)), []sessionReport{timeline(5000, 60000), status(meta.Paused)}},
		// Paused: the same position, dated again.
		{9000, nil, []sessionReport{timeline(5000, 60000)}},
		// Late by 5 s: one report, and the grid goes on.
		{18100, nil, []sessionReport{timeline(5000, 60000)}},
		{18200, nil, nil},
		{22500, nil, []sessionReport{timeline(5000, 60000)}},
	})
}

// On the PC of the captures, the next item's timeline comes 120 to 250 ms
// before its title (smtc-order-visible.txt, smtc-order-minimized.txt).
func TestThePlayerTellsTheNewTimelineBeforeTheTitle(t *testing.T) {
	b := immediateBehavior()
	b.Order, b.TitleAfterMs = orderTimelineFirst, 150
	play(t, newReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(song)), []sessionReport{timeline(0, 60000)}},
		{149, nil, nil},
		{150, nil, []sessionReport{display(song)}},
		{60000, hear(trackChanged(other)), []sessionReport{timeline(0, 30000)}},
		{60200, nil, []sessionReport{display(other)}},
	})
}

// On the PC of #962 and #963, the title comes first, and the timeline
// with the next dated report.
func TestThePlayerTellsTheTitleFirstAndTheTimelineWithTheNextReport(t *testing.T) {
	b := immediateBehavior()
	b.Order, b.ReportEveryMs = orderTitleFirst, 4500
	play(t, newReporter(b, t0), []step{
		{1000, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{1000, hear(trackChanged(song)), []sessionReport{display(song)}},
		{4500, nil, []sessionReport{timeline(3500, 60000)}},
	})
}

// The player tells a resume about 280 ms after the sound came back, with
// the position by then (smtc-order-pauses.txt: +282, +259, +283, +273,
// +292 ms).
func TestThePlayerTellsAResumeAfterTheSound(t *testing.T) {
	b := immediateBehavior()
	b.ResumeReportAfterMs = 280
	play(t, newReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(song)), []sessionReport{display(song), timeline(0, 60000)}},
		{5000, hear(statusChanged(meta.Paused)), []sessionReport{timeline(5000, 60000), status(meta.Paused)}},
		{8000, hear(statusChanged(meta.Playing)), nil},
		{8279, nil, nil},
		{8280, nil, []sessionReport{timeline(5280, 60000), status(meta.Playing)}},
	})
}

// On the PC of #963, the status came up to 10 s late, while the timeline
// went on (smtc-order-late-status.txt).
func TestThePlayerTellsItsStatusLate(t *testing.T) {
	b := immediateBehavior()
	b.StatusLagMs = 10000
	play(t, newReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0)}},
		{0, hear(trackChanged(song)), []sessionReport{display(song), timeline(0, 60000)}},
		{5000, hear(statusChanged(meta.Paused)), []sessionReport{timeline(5000, 60000)}},
		{9999, nil, nil},
		{10000, nil, []sessionReport{status(meta.Playing)}},
		{14999, nil, nil},
		{15000, nil, []sessionReport{status(meta.Paused)}},
	})
}

func TestThePlayerTellsItsStatusOnlyWithItsReports(t *testing.T) {
	b := immediateBehavior()
	b.StatusWithReports, b.ReportEveryMs = true, 4500
	play(t, newReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0)}},
		{0, hear(trackChanged(song)), []sessionReport{display(song), timeline(0, 60000)}},
		{4500, nil, []sessionReport{timeline(4500, 60000), status(meta.Playing)}},
		{5000, hear(statusChanged(meta.Paused)), []sessionReport{timeline(5000, 60000)}},
		{9000, nil, []sessionReport{timeline(5000, 60000), status(meta.Paused)}},
	})
}

// An item played again, the same title and length, is first told with the
// next dated report: 0.4 to 4.4 s into its second play on the PC of #963.
func TestThePlayerTellsARepeatWithItsNextReport(t *testing.T) {
	b := immediateBehavior()
	b.RepeatWithReports, b.ReportEveryMs = true, 4500
	short := meta.TrackInfo{Title: "Short", LengthMs: 8000}
	play(t, newReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(short)), []sessionReport{display(short), timeline(0, 8000)}},
		{4500, nil, []sessionReport{timeline(4500, 8000)}},
		{8000, hear(trackChanged(short)), nil},
		{9000, nil, []sessionReport{timeline(1000, 8000)}},
		// A restart is told at once.
		{10000, hear(meta.Event{Kind: meta.TrackChanged, Track: short, PositionMs: 0, Restart: true}), []sessionReport{timeline(0, 8000)}},
	})
}

func TestThePlayerTellsTheCoverAfterTheTitle(t *testing.T) {
	b := immediateBehavior()
	b.ThumbnailAfterMs = 400
	covered := song
	covered.ArtURL = "file:///C:/covers/cover-01.jpg"
	play(t, newReporter(b, t0), []step{
		{0, hear(trackChanged(covered)), []sessionReport{display(song), timeline(0, 60000)}},
		{399, nil, nil},
		{400, nil, []sessionReport{display(covered)}},
	})
}

// A player that does not follow a seek to 0 tells 0, then where it still
// is with its next report.
func TestARestartEchoedIsTakenBackByTheNextReport(t *testing.T) {
	b := immediateBehavior()
	b.ReportEveryMs = 4500
	r := newReporter(b, t0)
	play(t, r, []step{
		{0, hear(statusChanged(meta.Playing)), []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(song)), []sessionReport{display(song), timeline(0, 60000)}},
	})
	r.echo(at(3000))
	play(t, r, []step{
		{3000, nil, []sessionReport{timeline(0, 60000)}},
		{4500, nil, []sessionReport{timeline(4500, 60000)}},
	})
}

func TestASessionPublishedLateStartsWithWhatPlays(t *testing.T) {
	r := newReporter(immediateBehavior(), t0)
	r.heard(statusChanged(meta.Playing), at(0))
	r.heard(trackChanged(song), at(0))
	if got, want := r.snapshot(at(2000)), []sessionReport{display(song), timeline(2000, 60000), status(meta.Playing)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAReporterSaysWhenItIsNextDue(t *testing.T) {
	b := playerBehavior()
	r := newReporter(b, t0)
	if got := r.next(); !got.Equal(at(4500)) {
		t.Fatalf("next %v, want the first dated report", got)
	}
	r.heard(trackChanged(song), at(1000))
	r.take(at(1000))
	if got := r.next(); !got.Equal(at(1150)) {
		t.Fatalf("next %v, want the title, 150 ms after the timeline", got)
	}
	if got := newReporter(immediateBehavior(), t0).next(); !got.IsZero() {
		t.Fatalf("next %v with nothing to tell", got)
	}
}

func TestTheTimelinesSMTCBlockSetsTheBehavior(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	b, err := loadBehavior(write("none.json", `{"name": "x", "items": []}`))
	if err != nil || !reflect.DeepEqual(b, playerBehavior()) {
		t.Fatalf("no block: %+v, %v; want the player's way", b, err)
	}
	b, err = loadBehavior(write("some.json", `{"smtc": {"order": "title_first", "status_lag_ms": 10000, "report_every_ms": 0, "app_id": " "}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := playerBehavior()
	want.Order, want.StatusLagMs, want.ReportEveryMs = orderTitleFirst, 10000, 0
	if b.AppID == nil || *b.AppID != " " {
		t.Fatalf("app id %v, want one space", b.AppID)
	}
	b.AppID = nil
	if !reflect.DeepEqual(b, want) {
		t.Fatalf("got %+v, want %+v", b, want)
	}
	for _, bad := range []string{
		`{"smtc": {"oder": "title_first"}}`,
		`{"smtc": {"order": "late"}}`,
		`{"smtc": {"restart": "refuse"}}`,
		`{"smtc": {"status_lag_ms": -1}}`,
	} {
		if _, err := loadBehavior(write("bad.json", bad)); err == nil || !strings.Contains(err.Error(), "smtc") {
			t.Errorf("%s: %v, want an error about the smtc block", bad, err)
		}
	}
}
