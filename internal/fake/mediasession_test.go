package fake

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

func timeline(pos, length int64) SessionReport {
	return SessionReport{Kind: ReportTimeline, PositionMs: pos, LengthMs: length}
}

func status(s meta.Status) SessionReport { return SessionReport{Kind: ReportStatus, Status: s} }

func display(t meta.TrackInfo) SessionReport { return SessionReport{Kind: ReportDisplay, Track: t} }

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
	want []SessionReport
}

func hear(e meta.Event) *meta.Event { return &e }

func play(t *testing.T, r *Reporter, steps []step) {
	t.Helper()
	for i, st := range steps {
		if st.ev != nil {
			r.Heard(*st.ev, at(st.at))
		}
		if got := r.Take(at(st.at)); !reflect.DeepEqual(got, st.want) {
			t.Fatalf("step %d at %d ms: got %+v, want %+v", i, st.at, got, st.want)
		}
	}
}

func TestTheMediaSessionFollowsThePlayer(t *testing.T) {
	play(t, NewReporter(Behavior{}, t0), []step{
		{0, hear(meta.Event{Kind: meta.TrackChanged, PositionMs: -1}), []SessionReport{display(meta.TrackInfo{}), timeline(0, 0)}},
		{0, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1}), []SessionReport{timeline(0, 0), status(meta.Stopped)}},
		// The player says it plays, then what.
		{2000, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{2000, hear(trackChanged(song)), []SessionReport{display(song), timeline(0, 60000)}},
		// Paused 5 s in: the position it stopped at comes first.
		{7000, hear(statusChanged(meta.Paused)), []SessionReport{timeline(5000, 60000), status(meta.Paused)}},
		// Paused, the position stays.
		{9000, hear(statusChanged(meta.Playing)), []SessionReport{timeline(5000, 60000), status(meta.Playing)}},
		// A pause the timeline places says where.
		{10000, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Paused, PositionMs: 6100}), []SessionReport{timeline(6100, 60000), status(meta.Paused)}},
		{11000, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: 6100}), []SessionReport{timeline(6100, 60000), status(meta.Playing)}},
		{12000, hear(meta.Event{Kind: meta.Seeked, Track: song, PositionMs: 40000}), []SessionReport{timeline(40000, 60000)}},
		// Started again: only the position moves.
		{13000, hear(meta.Event{Kind: meta.TrackChanged, Track: song, PositionMs: 0, Restart: true}), []SessionReport{timeline(0, 60000)}},
		{14000, hear(trackChanged(other)), []SessionReport{display(other), timeline(0, 30000)}},
		// Never past the item's end.
		{50000, hear(meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1}), []SessionReport{timeline(30000, 30000), status(meta.Stopped)}},
		{50000, hear(meta.Event{Kind: meta.TrackChanged, PositionMs: -1}), []SessionReport{display(meta.TrackInfo{}), timeline(0, 0)}},
		{50000, hear(meta.Event{Kind: meta.VolumeChanged, Volume: 0.5, PositionMs: -1}), nil},
	})
}

// The player reports its timeline every 4.5 s, paused or not, on a grid
// that a pause or a new item does not move (smtc-order-pauses.txt).
func TestThePlayerReportsItsTimelineOnAGridOfItsOwn(t *testing.T) {
	b := Behavior{}
	b.ReportEveryMs = 4500
	play(t, NewReporter(b, t0), []step{
		{1000, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{1000, hear(trackChanged(song)), []SessionReport{display(song), timeline(0, 60000)}},
		{4499, nil, nil},
		{4500, nil, []SessionReport{timeline(3500, 60000)}},
		{6000, hear(statusChanged(meta.Paused)), []SessionReport{timeline(5000, 60000), status(meta.Paused)}},
		// Paused: the same position, dated again.
		{9000, nil, []SessionReport{timeline(5000, 60000)}},
		// Late by 5 s: one report, and the grid goes on.
		{18100, nil, []SessionReport{timeline(5000, 60000)}},
		{18200, nil, nil},
		{22500, nil, []SessionReport{timeline(5000, 60000)}},
	})
}

// On the PC of the captures, the next item's timeline comes 120 to 250 ms
// before its title (smtc-order-visible.txt, smtc-order-minimized.txt).
func TestThePlayerTellsTheNewTimelineBeforeTheTitle(t *testing.T) {
	b := Behavior{}
	b.TitleLagMs = 150
	play(t, NewReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(song)), []SessionReport{timeline(0, 60000)}},
		{149, nil, nil},
		{150, nil, []SessionReport{display(song)}},
		{60000, hear(trackChanged(other)), []SessionReport{timeline(0, 30000)}},
		{60200, nil, []SessionReport{display(other)}},
	})
}

// On the PC of #963, the title came 3 to 4 s before its timeline, which
// came with a dated report. Until the timeline is told, the dated reports
// wait: none says where the player is in an item it has not timed yet.
func TestThePlayerTellsTheTitleFirstAndTheTimelineLate(t *testing.T) {
	b := Behavior{TimelineLagMs: 2000, ReportEveryMs: 4500}
	play(t, NewReporter(b, t0), []step{
		{3000, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{3000, hear(trackChanged(song)), []SessionReport{display(song)}},
		{4500, nil, nil},
		// A pause before the timeline: its status alone.
		{4600, hear(statusChanged(meta.Paused)), []SessionReport{status(meta.Paused)}},
		{4700, hear(statusChanged(meta.Playing)), []SessionReport{status(meta.Playing)}},
		{5000, nil, []SessionReport{timeline(1900, 60000)}},
		{9000, nil, []SessionReport{timeline(5900, 60000)}},
	})
}

// The player tells a resume about 280 ms after the sound came back, with
// the position by then (smtc-order-pauses.txt: +282, +259, +283, +273,
// +292 ms).
func TestThePlayerTellsAResumeAfterTheSound(t *testing.T) {
	b := Behavior{}
	b.ResumeLagMs = 280
	play(t, NewReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(song)), []SessionReport{display(song), timeline(0, 60000)}},
		{5000, hear(statusChanged(meta.Paused)), []SessionReport{timeline(5000, 60000), status(meta.Paused)}},
		{8000, hear(statusChanged(meta.Playing)), nil},
		{8279, nil, nil},
		{8280, nil, []SessionReport{timeline(5280, 60000), status(meta.Playing)}},
	})
}

// On the PC of #963, the status came up to 10 s late, while the timeline
// went on (smtc-order-late-status.txt).
func TestThePlayerTellsItsStatusLate(t *testing.T) {
	b := Behavior{}
	b.StatusLagMs = 10000
	play(t, NewReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0)}},
		{0, hear(trackChanged(song)), []SessionReport{display(song), timeline(0, 60000)}},
		{5000, hear(statusChanged(meta.Paused)), []SessionReport{timeline(5000, 60000)}},
		{9999, nil, nil},
		{10000, nil, []SessionReport{status(meta.Playing)}},
		{14999, nil, nil},
		{15000, nil, []SessionReport{status(meta.Paused)}},
	})
}

func TestThePlayerTellsItsStatusOnlyWithItsReports(t *testing.T) {
	b := Behavior{}
	b.StatusWithReports, b.ReportEveryMs = true, 4500
	play(t, NewReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0)}},
		{0, hear(trackChanged(song)), []SessionReport{display(song), timeline(0, 60000)}},
		{4500, nil, []SessionReport{timeline(4500, 60000), status(meta.Playing)}},
		{5000, hear(statusChanged(meta.Paused)), []SessionReport{timeline(5000, 60000)}},
		{9000, nil, []SessionReport{timeline(5000, 60000), status(meta.Paused)}},
	})
}

// An item played again, the same title and length, is first told with the
// next dated report: 0.4 to 4.4 s into its second play on the PC of #963.
func TestThePlayerTellsARepeatWithItsNextReport(t *testing.T) {
	b := Behavior{}
	b.LateRepeat, b.ReportEveryMs = true, 4500
	short := meta.TrackInfo{Title: "Short", LengthMs: 8000}
	play(t, NewReporter(b, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(short)), []SessionReport{display(short), timeline(0, 8000)}},
		{4500, nil, []SessionReport{timeline(4500, 8000)}},
		{8000, hear(trackChanged(short)), nil},
		{9000, nil, []SessionReport{timeline(1000, 8000)}},
		// A restart is told at once.
		{10000, hear(meta.Event{Kind: meta.TrackChanged, Track: short, PositionMs: 0, Restart: true}), []SessionReport{timeline(0, 8000)}},
	})
}

func TestThePlayerTellsTheCoverAfterTheTitle(t *testing.T) {
	b := Behavior{}
	b.CoverLagMs = 400
	covered := song
	covered.ArtURL = "file:///C:/covers/cover-01.jpg"
	play(t, NewReporter(b, t0), []step{
		{0, hear(trackChanged(covered)), []SessionReport{display(song), timeline(0, 60000)}},
		{399, nil, nil},
		{400, nil, []SessionReport{display(covered)}},
	})
}

// A player that does not follow a seek to 0 tells 0, then where it still
// is with its next report.
func TestARestartEchoedIsTakenBackByTheNextReport(t *testing.T) {
	b := Behavior{}
	b.ReportEveryMs = 4500
	r := NewReporter(b, t0)
	play(t, r, []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(song)), []SessionReport{display(song), timeline(0, 60000)}},
	})
	r.Echo(at(3000))
	play(t, r, []step{
		{3000, nil, []SessionReport{timeline(0, 60000)}},
		{4500, nil, []SessionReport{timeline(4500, 60000)}},
	})
}

func TestASessionPublishedLateStartsWithWhatPlays(t *testing.T) {
	r := NewReporter(Behavior{}, t0)
	r.Heard(statusChanged(meta.Playing), at(0))
	r.Heard(trackChanged(song), at(0))
	if got, want := r.Snapshot(at(2000)), []SessionReport{display(song), timeline(2000, 60000), status(meta.Playing)}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestAReporterSaysWhenItIsNextDue(t *testing.T) {
	b := PlayerBehavior()
	r := NewReporter(b, t0)
	if got := r.Next(); !got.Equal(at(4500)) {
		t.Fatalf("next %v, want the first dated report", got)
	}
	r.Heard(trackChanged(song), at(1000))
	r.Take(at(1000))
	if got := r.Next(); !got.Equal(at(1150)) {
		t.Fatalf("next %v, want the title, 150 ms after the timeline", got)
	}
	if got := NewReporter(Behavior{}, t0).Next(); !got.IsZero() {
		t.Fatalf("next %v with nothing to tell", got)
	}
}

func TestTheTimelinesMediaSessionBlockSetsTheBehavior(t *testing.T) {
	dir := t.TempDir()
	write := func(name, s string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	b, err := LoadBehavior(write("none.json", `{"name": "x", "items": []}`))
	if err != nil || !reflect.DeepEqual(b, PlayerBehavior()) {
		t.Fatalf("no block: %+v, %v; want the player's way", b, err)
	}
	// A block says the whole way: what it leaves out is told at once.
	b, err = LoadBehavior(write("some.json", `{"media_session": {"timeline_lag_ms": 3500, "status_lag_ms": 10000, "app_id": " ", "restart": "refuse"}}`))
	if err != nil {
		t.Fatal(err)
	}
	if b.AppID == nil || *b.AppID != " " {
		t.Fatalf("app id %v, want one space", b.AppID)
	}
	b.AppID = nil
	if want := (Behavior{TimelineLagMs: 3500, StatusLagMs: 10000, Restart: RestartRefuse}); !reflect.DeepEqual(b, want) {
		t.Fatalf("got %+v, want %+v", b, want)
	}
	// The in-recorder fake player's fields are known, those it alone
	// plays too.
	b, err = LoadBehavior(write("shared.json", `{"media_session": {"report_every_ms": 4500, "title_lag_ms": 3000, "no_timeline": [{"at_ms": 1000, "for_ms": 500}], "no_playback_info": []}}`))
	if err != nil || b.ReportEveryMs != 4500 || b.TitleLagMs != 3000 || len(b.NoTimeline) != 1 || b.NoTimeline[0] != (Moment{AtMs: 1000, ForMs: 500}) {
		t.Fatalf("the shared fields: %+v, %v", b, err)
	}
	// The old name is not this block.
	if b, err := LoadBehavior(write("old.json", `{"smtc": {"status_lag_ms": 10000}}`)); err != nil || !reflect.DeepEqual(b, PlayerBehavior()) {
		t.Fatalf("an smtc block: %+v, %v; want the player's way", b, err)
	}
	for _, bad := range []string{
		`{"media_session": {"order": "title_first"}}`,
		`{"media_session": {"restart": "late"}}`,
		`{"media_session": {"status_lag_ms": -1}}`,
		`{"media_session": {"no_timeline": [{"at": 1000}]}}`,
	} {
		if _, err := LoadBehavior(write("bad.json", bad)); err == nil || !strings.Contains(err.Error(), "media_session") {
			t.Errorf("%s: %v, want an error about the media_session block", bad, err)
		}
	}
}

func TestTheFakePlayerSaysHowItTellsTheSession(t *testing.T) {
	for b, want := range map[*Behavior]string{
		{}:                    "each change told at once",
		ptr(PlayerBehavior()): "the title 150 ms late, a report every 4500 ms, a resume told 280 ms late, a repeat told with the next report",
		{NoTimeline: []Moment{{1000, 500}}, Restart: RestartRefuse}: "a seek to 0 refused, no_timeline and no_playback_info left out: a media session cannot answer nothing",
		{Gone: []Moment{{1000, 60000}}}:                             "gone left out: the session stays published",
	} {
		if got := Describe(*b); got != want {
			t.Errorf("%+v: %q, want %q", *b, got, want)
		}
	}
}

func ptr[T any](v T) *T { return &v }
