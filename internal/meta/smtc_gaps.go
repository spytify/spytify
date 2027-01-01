package meta

import (
	"strconv"
	"time"
)

// noTimelineFor is how long a session with no timeline lasts before it is
// reported while still going on; tests shorten it.
var noTimelineFor = 10 * time.Second

// noTimeline follows the reads of a session with no timeline, which nobody
// has seen happen (#933): the first such moment of a watch is reported once
// the timeline is back, or once it lasted noTimelineFor.
type noTimeline struct {
	reads      int
	from       time.Time
	state, app string
	reported   bool
}

func (g *noTimeline) next(p playerPoll, now time.Time) (Event, bool) {
	// A read with no playback info says nothing of the timeline either.
	if p.skip && !p.noTimeline {
		return Event{}, false
	}
	if p.skip {
		if g.reads == 0 {
			g.from, g.state, g.app = now, p.State, p.app
		}
		g.reads++
	}
	if g.reads == 0 || g.reported || (p.skip && now.Sub(g.from) < noTimelineFor) {
		return Event{}, false
	}
	g.reported = true
	e := Event{Kind: NoTimeline, PositionMs: -1, Facts: map[string]string{
		"smtc.reads":  strconv.Itoa(g.reads),
		"smtc.gap_ms": strconv.FormatInt(now.Sub(g.from).Milliseconds(), 10),
		"smtc.back":   map[bool]string{true: "no", false: "yes"}[p.skip],
		"smtc.state":  g.state,
		"smtc.app":    g.app,
	}}
	return e, true
}

// noSessionFor is how long the player goes without a media session before
// it is said; tests shorten it.
var noSessionFor = 5 * time.Second

// noSession says a player that runs with no media session for noSessionFor:
// it tells Windows nothing of what it plays, so no track is ever seen
// (#960). It says too when that is over: the session came, or the player
// quit. Whether the player runs is asked once per noSessionFor at most, as
// finding its process lists them all.
type noSession struct {
	since    time.Time
	reported bool
}

func (n *noSession) next(p playerPoll, now time.Time, running func() bool, apps func() ([]string, error)) (Event, bool) {
	if p.Running || p.skip {
		n.since = time.Time{}
		return n.over()
	}
	if running == nil || p.Error != "" {
		return Event{}, false
	}
	if n.since.IsZero() {
		n.since = now
	}
	if now.Sub(n.since) < noSessionFor {
		return Event{}, false
	}
	n.since = now
	if !running() {
		return n.over()
	}
	if n.reported {
		return Event{}, false
	}
	n.reported = true
	e := Event{Kind: NoMediaSession, PositionMs: -1}
	if list, err := apps(); err != nil {
		e.Facts = map[string]string{"smtc.sessions": "unknown: " + err.Error()}
	} else {
		e.Facts = map[string]string{"smtc.sessions": SessionsText(list)}
		e.NoAppID = NoAppID(list)
	}
	return e, true
}

func (n *noSession) over() (Event, bool) {
	if !n.reported {
		return Event{}, false
	}
	n.reported = false
	return Event{Kind: MediaSessionFound, PositionMs: -1}, true
}
