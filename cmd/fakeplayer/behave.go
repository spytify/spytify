package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

// How the player tells its media session (Windows) what it does, as the
// "smtc" block of a timeline sets it. Only this program reads that block:
// fake.Load leaves it. A timeline without one gets the player's own way, as
// the captures of internal/meta/testdata/smtc-order-*.txt show it.

const (
	// orderTogether tells the title and the timeline of a new item at
	// once.
	orderTogether = "together"
	// orderTimelineFirst tells the new item's timeline (position 0, its
	// length) first, under the last item's title, then its title
	// TitleAfterMs later: the player on the PC of the captures.
	orderTimelineFirst = "timeline_first"
	// orderTitleFirst tells the new title at once, and its timeline only
	// with the next dated report: the player on the PC of #962 and #963.
	orderTitleFirst = "title_first"

	restartObey = "obey"
	// restartEcho answers a seek to 0 with a report at 0 and nothing
	// more: the next report says where the player still is.
	restartEcho = "echo"
)

type behavior struct {
	// Session false publishes no media session: the player's media
	// controls are off, and nothing says what it plays (#960, #976).
	Session bool `json:"session"`
	// SessionAfterMs publishes the session this long after the start.
	SessionAfterMs int64 `json:"session_after_ms"`
	// AppID, when set, is the app id the session is published under.
	// " " gives a session whose app id names no one (#965); "" is the
	// executable's name, as when it is not set.
	AppID *string `json:"app_id"`
	// ReportEveryMs dates a timeline report this often, playing or paused,
	// on a grid of its own that no change moves; 0 never does.
	ReportEveryMs int64 `json:"report_every_ms"`
	// Order is how a new item is told: together, timeline_first or
	// title_first.
	Order        string `json:"order"`
	TitleAfterMs int64  `json:"title_after_ms"`
	// ThumbnailAfterMs tells the cover this long after the title.
	ThumbnailAfterMs int64 `json:"thumbnail_after_ms"`
	// ResumeReportAfterMs tells a resume this long after the sound came
	// back, with the position by then.
	ResumeReportAfterMs int64 `json:"resume_report_after_ms"`
	// StatusLagMs tells a new status this late; the timeline is not late.
	StatusLagMs int64 `json:"status_lag_ms"`
	// StatusWithReports tells a new status only with the dated reports.
	StatusWithReports bool `json:"status_with_reports"`
	// RepeatWithReports leaves an item played again, the same title and
	// length as the one before, to the next dated report: it is first
	// told up to ReportEveryMs into its second play.
	RepeatWithReports bool `json:"repeat_with_reports"`
	// Restart is how a seek to 0 from the session is met: obey or echo.
	Restart string `json:"restart"`
}

// playerBehavior is the player's way on the PC of the captures.
func playerBehavior() behavior {
	return behavior{
		Session:             true,
		ReportEveryMs:       4500,
		Order:               orderTimelineFirst,
		TitleAfterMs:        150,
		ResumeReportAfterMs: 280,
		RepeatWithReports:   true,
		Restart:             restartObey,
	}
}

// immediateBehavior tells each change at once, and nothing more.
func immediateBehavior() behavior {
	return behavior{Session: true, Order: orderTogether, Restart: restartObey}
}

// loadBehavior reads the "smtc" block of the timeline at path over the
// player's way.
func loadBehavior(path string) (behavior, error) {
	b := playerBehavior()
	data, err := os.ReadFile(path)
	if err != nil {
		return b, err
	}
	var tl struct {
		SMTC json.RawMessage `json:"smtc"`
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		return b, fmt.Errorf("%s: %w", path, err)
	}
	if tl.SMTC == nil {
		return b, nil
	}
	dec := json.NewDecoder(bytes.NewReader(tl.SMTC))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, fmt.Errorf("%s: smtc: %w", path, err)
	}
	if !slices.Contains([]string{orderTogether, orderTimelineFirst, orderTitleFirst}, b.Order) {
		return b, fmt.Errorf("%s: smtc: order %q is none of together, timeline_first, title_first", path, b.Order)
	}
	if b.Restart != restartObey && b.Restart != restartEcho {
		return b, fmt.Errorf("%s: smtc: restart %q is neither obey nor echo", path, b.Restart)
	}
	for _, v := range []int64{b.SessionAfterMs, b.ReportEveryMs, b.TitleAfterMs, b.ThumbnailAfterMs, b.ResumeReportAfterMs, b.StatusLagMs} {
		if v < 0 {
			return b, fmt.Errorf("%s: smtc: a time is negative", path)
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

// display tells t at at, and its cover ThumbnailAfterMs later.
func (r *reporter) display(at time.Time, t meta.TrackInfo) {
	if r.b.ThumbnailAfterMs > 0 && t.ArtURL != "" {
		bare := t
		bare.ArtURL = ""
		r.add(at, sessionReport{kind: reportDisplay, track: bare})
		at = at.Add(ms(r.b.ThumbnailAfterMs))
	}
	r.add(at, sessionReport{kind: reportDisplay, track: t})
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
			r.add(now, sessionReport{kind: reportDisplay})
			r.addTimeline(now)
		case ev.Restart:
			// Only the position moves.
			r.addTimeline(now)
		case repeat && r.b.RepeatWithReports && r.b.ReportEveryMs > 0:
			// The same title and length: nothing changes until the next
			// dated report puts the position back near 0.
		case r.b.Order == orderTimelineFirst:
			r.addTimeline(now)
			r.display(now.Add(ms(r.b.TitleAfterMs)), t)
		case r.b.Order == orderTitleFirst && r.b.ReportEveryMs > 0:
			r.display(now, t)
		default:
			r.display(now, t)
			r.addTimeline(now)
		}
	case meta.Seeked:
		r.addTimeline(now)
	case meta.StatusChanged:
		at := now
		if was == meta.Paused && ev.Status == meta.Playing {
			at = now.Add(ms(r.b.ResumeReportAfterMs))
		}
		// The position it starts from comes first, so that the status
		// never plays on from a stale one.
		r.addTimeline(at)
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
			out = append(out, r.truth.timeline(now))
			if r.b.StatusWithReports {
				out = append(out, sessionReport{kind: reportStatus, status: r.truth.status})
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
