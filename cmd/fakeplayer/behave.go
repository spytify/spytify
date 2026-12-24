package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

// How the player tells its media session (Windows) what it plays. A
// timeline with no "media_session" block gets the player's own way, as
// the captures of internal/meta/testdata/smtc-order-*.txt show it. A block
// says the whole way: what it leaves out is told straight, at once.

const (
	restartObey = "obey"
	// restartEcho answers a seek to 0 with a report at 0, and plays on:
	// the next report says where the player still is.
	restartEcho = "echo"
	// restartRefuse answers a seek to 0 with nothing.
	restartRefuse = "refuse"
)

// behavior is a timeline's "media_session" block. Its first fields are
// those of the in-recorder fake player's (internal/fake), with the same
// meaning; the others are this program's own.
type behavior struct {
	// ReportEveryMs dates a timeline report this often, on a grid of its
	// own that no change moves; 0 never does. The player reports every
	// 4.5 s (#963), paused too: so does this one.
	ReportEveryMs int64 `json:"report_every_ms"`
	// TitleLagMs and TimelineLagMs are how late an item's title, and its
	// timeline, are told after the item starts, in either order: one PC
	// told the timeline 120 to 250 ms first, another the title 3 to 4 s
	// first (#963). Until its timeline is told, the dated reports wait.
	TitleLagMs    int64 `json:"title_lag_ms"`
	TimelineLagMs int64 `json:"timeline_lag_ms"`
	// StatusLagMs tells a new status this late; the timeline is not late.
	StatusLagMs int64 `json:"status_lag_ms"`
	// NoTimeline and NoPlaybackInfo are moments a session answers with
	// nothing. A player's media session cannot make Windows do that: only
	// the in-recorder fake player plays them.
	NoTimeline     []moment `json:"no_timeline"`
	NoPlaybackInfo []moment `json:"no_playback_info"`

	// NoSession publishes no media session: the player's media controls
	// are off, and nothing says what it plays (#960, #976).
	NoSession bool `json:"no_session"`
	// SessionLagMs publishes the session this long after the start, with
	// what plays then.
	SessionLagMs int64 `json:"session_lag_ms"`
	// AppID, when set, is the app id the session is published under.
	// " " gives a session whose app id names no one (#965); "" is the
	// executable's name, as when it is not set.
	AppID *string `json:"app_id"`
	// ResumeLagMs tells a resume this long after the sound came back,
	// with the position by then.
	ResumeLagMs int64 `json:"resume_lag_ms"`
	// CoverLagMs tells an item's cover this long after the item starts,
	// and never before its title.
	CoverLagMs int64 `json:"cover_lag_ms"`
	// LateRepeat leaves an item played again, the same title and length
	// as the one before, to the next dated report: it is first told up to
	// ReportEveryMs into its second play.
	LateRepeat bool `json:"late_repeat"`
	// StatusWithReports tells a new status only with the dated reports.
	StatusWithReports bool `json:"status_with_reports"`
	// Restart is how a seek to 0 from the session is met: obey (or
	// empty), echo or refuse.
	Restart string `json:"restart"`
}

type moment struct {
	AtMs  int64 `json:"at_ms"`
	ForMs int64 `json:"for_ms"`
}

// playerBehavior is the player's way on the PC of the captures: the
// timeline 120 to 250 ms before the title, a report every 4.5 s, a resume
// told 260 to 290 ms after the sound.
func playerBehavior() behavior {
	return behavior{ReportEveryMs: 4500, TitleLagMs: 150, ResumeLagMs: 280, LateRepeat: true}
}

// loadBehavior reads the "media_session" block of the timeline at path.
// An unknown field in the block is an error: fake.Load leaves the block,
// so nothing else would say it.
func loadBehavior(path string) (behavior, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return behavior{}, err
	}
	var tl struct {
		MediaSession json.RawMessage `json:"media_session"`
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		return behavior{}, fmt.Errorf("%s: %w", path, err)
	}
	if tl.MediaSession == nil {
		return playerBehavior(), nil
	}
	var b behavior
	dec := json.NewDecoder(bytes.NewReader(tl.MediaSession))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("%s: media_session: %w", path, err)
	}
	if !slices.Contains([]string{"", restartObey, restartEcho, restartRefuse}, b.Restart) {
		return b, fmt.Errorf("%s: media_session: restart %q is none of obey, echo, refuse", path, b.Restart)
	}
	for _, v := range []int64{b.ReportEveryMs, b.TitleLagMs, b.TimelineLagMs, b.StatusLagMs, b.SessionLagMs, b.ResumeLagMs, b.CoverLagMs} {
		if v < 0 {
			return b, fmt.Errorf("%s: media_session: a time is negative", path)
		}
	}
	return b, nil
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// due is a report to publish at a time.
type due struct {
	at time.Time
	r  sessionReport
	// now computes a timeline report at the time it is published, as
	// the player reads its position then; otherwise r is published as it
	// is.
	now bool
}

// reporter decides what the media session is told, and when, from what
// the player makes heard. It is driven by one goroutine, with the time
// given: heard for each event, then take at next.
type reporter struct {
	b     behavior
	truth mediaState
	queue []due
	grid  time.Time // the next dated report; zero for none
	// timelineAt is when the item's timeline is told: until then, the
	// dated reports wait.
	timelineAt time.Time
	// last is the item last heard, to tell a repeat.
	last meta.TrackInfo
}

func newReporter(b behavior, start time.Time) *reporter {
	r := &reporter{b: b}
	if b.ReportEveryMs > 0 {
		r.grid = start.Add(ms(b.ReportEveryMs))
	}
	return r
}

func (r *reporter) add(at time.Time, rep sessionReport) {
	r.queue = append(r.queue, due{at: at, r: rep})
}

func (r *reporter) addTimeline(at time.Time) {
	r.queue = append(r.queue, due{at: at, r: sessionReport{kind: reportTimeline}, now: true})
}

// started tells the item t, which started at now: its title, its cover and
// its timeline, each at its lag.
func (r *reporter) started(t meta.TrackInfo, now time.Time) {
	title := now.Add(ms(r.b.TitleLagMs))
	if cover := now.Add(ms(r.b.CoverLagMs)); cover.After(title) && t.ArtURL != "" {
		bare := t
		bare.ArtURL = ""
		r.add(title, sessionReport{kind: reportDisplay, track: bare})
		title = cover
	}
	r.add(title, sessionReport{kind: reportDisplay, track: t})
	r.timelineAt = now.Add(ms(r.b.TimelineLagMs))
	r.addTimeline(r.timelineAt)
}

// heard takes an event the player made heard at now.
func (r *reporter) heard(ev meta.Event, now time.Time) {
	was := r.truth.status
	r.truth.apply(ev, now)
	switch ev.Kind {
	case meta.TrackChanged:
		t := ev.Track
		repeat := !ev.Restart && !t.Empty() && t.Title == r.last.Title && t.LengthMs == r.last.LengthMs
		if !t.Empty() {
			r.last = t
		}
		switch {
		case t.Empty():
			r.timelineAt = now
			r.add(now, sessionReport{kind: reportDisplay})
			r.addTimeline(now)
		case ev.Restart:
			// Only the position moves.
			r.addTimeline(now)
		case repeat && r.b.LateRepeat && r.b.ReportEveryMs > 0:
			// The same title and length: nothing changes until the next
			// dated report puts the position back near 0.
		default:
			r.started(t, now)
		}
	case meta.Seeked:
		r.addTimeline(now)
	case meta.StatusChanged:
		at := now
		if was == meta.Paused && ev.Status == meta.Playing {
			at = now.Add(ms(r.b.ResumeLagMs))
		}
		// The position it starts from comes first, so that the status
		// never plays on from a stale one; an item whose timeline is
		// still to come has none to tell.
		if !at.Before(r.timelineAt) {
			r.addTimeline(at)
		}
		if !r.b.StatusWithReports || r.b.ReportEveryMs == 0 {
			r.add(at.Add(ms(r.b.StatusLagMs)), sessionReport{kind: reportStatus, status: ev.Status})
		}
	}
}

// echo answers a seek to 0 that the player does not follow: a report at
// 0, which the next one takes back.
func (r *reporter) echo(now time.Time) {
	r.add(now, sessionReport{kind: reportTimeline, positionMs: 0, lengthMs: r.truth.track.LengthMs})
}

// snapshot is everything the session is to show now: what plays, where,
// and whether it plays. A session published late starts with it.
func (r *reporter) snapshot(now time.Time) []sessionReport {
	return []sessionReport{{kind: reportDisplay, track: r.truth.track}, r.truth.timeline(now), {kind: reportStatus, status: r.truth.status}}
}

// next is when the next report is due; zero when none is.
func (r *reporter) next() time.Time {
	var n time.Time
	for _, d := range r.queue {
		if n.IsZero() || d.at.Before(n) {
			n = d.at
		}
	}
	if !r.grid.IsZero() && (n.IsZero() || r.grid.Before(n)) {
		n = r.grid
	}
	return n
}

// take gives the reports due by now, in the order of their times, and of
// their making for the same time. Positions are as of now: the session is
// told them now.
func (r *reporter) take(now time.Time) []sessionReport {
	var out []sessionReport
	for {
		i := -1
		for j, d := range r.queue {
			if !d.at.After(now) && (i < 0 || d.at.Before(r.queue[i].at)) {
				i = j
			}
		}
		gridDue := !r.grid.IsZero() && !r.grid.After(now)
		if gridDue && (i < 0 || r.grid.Before(r.queue[i].at)) {
			if !r.grid.Before(r.timelineAt) {
				out = append(out, r.truth.timeline(now))
				if r.b.StatusWithReports {
					out = append(out, sessionReport{kind: reportStatus, status: r.truth.status})
				}
			}
			// One report, however late: the times it missed are skipped.
			for !r.grid.After(now) {
				r.grid = r.grid.Add(ms(r.b.ReportEveryMs))
			}
			continue
		}
		if i < 0 {
			return out
		}
		d := r.queue[i]
		r.queue = slices.Delete(r.queue, i, i+1)
		if d.now {
			d.r = r.truth.timeline(now)
		}
		out = append(out, d.r)
	}
}

// describe says how the session is told, for the output.
func describe(b behavior) string {
	var s []string
	for _, f := range []struct {
		n    int64
		what string
	}{
		{b.TitleLagMs, "the title %d ms late"}, {b.TimelineLagMs, "the timeline %d ms late"},
		{b.CoverLagMs, "the cover %d ms late"}, {b.ReportEveryMs, "a report every %d ms"},
		{b.ResumeLagMs, "a resume told %d ms late"}, {b.StatusLagMs, "the status %d ms late"},
		{b.SessionLagMs, "published %d ms late"},
	} {
		if f.n > 0 {
			s = append(s, fmt.Sprintf(f.what, f.n))
		}
	}
	if b.StatusWithReports && b.ReportEveryMs > 0 {
		s = append(s, "the status only with the reports")
	}
	if b.LateRepeat && b.ReportEveryMs > 0 {
		s = append(s, "a repeat told with the next report")
	}
	switch b.Restart {
	case restartEcho:
		s = append(s, "a seek to 0 told and not made")
	case restartRefuse:
		s = append(s, "a seek to 0 refused")
	}
	if b.AppID != nil {
		s = append(s, fmt.Sprintf("app id %q", *b.AppID))
	}
	if len(b.NoTimeline) > 0 || len(b.NoPlaybackInfo) > 0 {
		s = append(s, "no_timeline and no_playback_info left out: a media session cannot answer nothing")
	}
	if len(s) == 0 {
		return "each change told at once"
	}
	return strings.Join(s, ", ")
}
