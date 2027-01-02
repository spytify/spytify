package meta

import (
	"math"
	"time"
)

// pollTracker turns the stream of polls into change events.
type pollTracker struct {
	unit    string
	started bool
	running bool
	last    TrackInfo
	status  Status
	lastPos int64
	lastAt  time.Time
	// volume is the last volume reported, from 0 to 1, once known.
	volume      float64
	volumeKnown bool
	// ask is the backend's restart asked by Spytify, nil for none.
	ask *restartAsk
	// reported is the date of the last dated report seen.
	reported time.Time
	// ahead is since when a dated report has given the item a length of
	// another item at its start, the next item's timeline come before its
	// title; zero when not. aheadFrom is where the item stood then.
	ahead     time.Time
	aheadFrom int64
	// staleAt is the date of a report still about the last item when the
	// next one's title came first: its length is not the new item's.
	staleAt time.Time
	// lastReport is the date of the last fresh dated report, of the item
	// lastReportOf at lastReportPos: the next report of the same item is
	// measured against it, not against the wall clock and the status.
	lastReport    time.Time
	lastReportPos time.Duration
	lastReportOf  TrackInfo
	// fell is how far the last poll, playing, fell back near the item's
	// start, short of a restart from further on; 0 when it did not. The
	// next poll tells a restart, still playing, from a pause (#1008).
	fell int64
}

// expected is where the player should be at p from the last poll: as far
// on as the clock went while it played. It is -1 when unknown.
func (k *pollTracker) expected(p playerPoll) int64 {
	if k.lastPos < 0 || p.at.IsZero() || k.lastAt.IsZero() {
		return -1
	}
	e := k.lastPos
	if k.status == Playing {
		e += p.at.Sub(k.lastAt).Milliseconds()
	}
	return e
}

// volumeChange is a VolumeChanged for a volume first known or changed.
func (k *pollTracker) volumeChange(p playerPoll) []Event {
	if p.Volume == nil || p.Track == nil {
		return nil
	}
	v := *p.Volume / 100
	if k.volumeKnown && v == k.volume {
		return nil
	}
	k.volume, k.volumeKnown = v, true
	return []Event{{Kind: VolumeChanged, Volume: v, PositionMs: -1}}
}

// A position that jumps back near zero on the same item is a restart.
const (
	restartFromMs = 3000
	// endResetMs: a player that reports 0:00 within this much of an item's
	// end is between two items, not starting this one over.
	endResetMs = 3000
	// seekSlackMs is how far the position may drift from the wall clock
	// between two polls before it counts as a seek.
	seekSlackMs = 2000
	restartToMs = 1500
	// repeatToMs: a dated report this near the start of the item that
	// was at its end, same title and length, is the item played again.
	// A player that reports every 4.5 s may first report the second play
	// that far in.
	repeatToMs = 5000
	// titleWaitMs is how long a timeline of another length may wait for
	// its title before it counts as the same title started over. The
	// player told the title 120 to 250 ms after the timeline, on the next
	// read of a watch that reads every 250 ms, at each of the 11 changes
	// of two PCs' captures (#980, #1134). A longer wait starts the same
	// title's next item late: 2 s late, a track lost its first 2 s.
	titleWaitMs = 250
)

func (k *pollTracker) next(p playerPoll) []Event {
	pos := int64(-1)
	if p.Position != nil {
		pos = int64(math.Round(*p.Position * 1000))
	}
	fell := k.fell
	k.fell = 0
	if !k.started {
		// The first poll keeps what every other poll keeps, so the second
		// is measured against it (#1106).
		k.started = true
		k.running = p.Running
		if !p.Running {
			k.status = Stopped
			return []Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}
		}
		k.last, k.status, k.lastPos, k.lastAt = p.info(k.unit), p.status(), pos, p.at
		if !p.reported.IsZero() {
			k.reported = p.reported
		}
		k.noteReport(p, k.last)
		return append([]Event{{Kind: TrackChanged, Track: k.last, PositionMs: pos}, {Kind: StatusChanged, Status: k.status, PositionMs: pos}}, k.volumeChange(p)...)
	}
	if !p.Running {
		if k.running {
			k.running, k.last, k.status, k.volumeKnown = false, TrackInfo{}, Stopped, false
			return []Event{{Kind: PlayerGone, PositionMs: -1}}
		}
		return nil
	}
	var out []Event
	if !k.running {
		k.running = true
		out = append(out, Event{Kind: PlayerAppeared, PositionMs: -1})
	}
	info := p.info(k.unit)
	dated := !p.reported.IsZero()
	fresh := dated && !p.reported.Equal(k.reported)
	if dated {
		k.reported = p.reported
	}
	// The title came before its timeline: until the next report, the
	// length is the last item's, not this one's.
	if !k.staleAt.IsZero() {
		if dated && p.reported.Equal(k.staleAt) {
			info.LengthMs = 0
		} else {
			k.staleAt = time.Time{}
		}
	}
	if k.timelineAhead(p, info, fresh) {
		if p.at.Sub(k.ahead) >= titleWaitMs*time.Millisecond {
			// No other title came: the same title, at another length,
			// started over when it was further on, as any restart;
			// near its start, the player only told its length again.
			restart := k.aheadFrom > restartFromMs
			k.ahead, k.last = time.Time{}, info
			out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: restart})
		}
	} else if ahead := k.titleAhead(info, pos, k.expected(p), dated); ahead && (pos < info.LengthMs-endResetMs || sameItem(info, k.lastReportOf)) {
		// Renamed before its end, or reported under its new name: the
		// same item plays on under another name. No item is told, and
		// the last one keeps the name told, the recorder's.
	} else if !equalInfo(info, k.last) {
		evPos := pos
		if ahead {
			k.staleAt, info.LengthMs, evPos = p.reported, 0, -1
		}
		k.last = info
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: evPos})
	} else if !info.Empty() && k.status == Playing && k.ask.made(p.at, pos, k.expected(p)) {
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if fresh && !info.Empty() && info.LengthMs > 0 && p.status() == Playing && p.reportPos < repeatToMs*time.Millisecond && k.lastPos >= info.LengthMs-endResetMs && k.lastPos-pos > restartBackMs {
		// A dated report back at the start of the item that was at its
		// end, same title and length, is that item played again: a
		// repeat, or the same song twice in a row. The next item comes
		// with its own title or length. Back is a fall: an item under
		// endResetMs+repeatToMs is near its end and its start at once
		// while it plays on.
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if !info.Empty() && pos >= 0 && pos < restartToMs && info.LengthMs > 0 && k.lastPos >= info.LengthMs-endResetMs {
		// The item ended; the next one's metadata follows.
	} else if !info.Empty() && pos >= 0 && pos < restartToMs && k.lastPos-pos > restartFromMs {
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if fell > 0 && !info.Empty() && p.status() == Playing && pos >= 0 && pos < restartToMs {
		// Still playing near its start a poll after it fell there: the
		// item started over, however little it had played.
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if !dated && !info.Empty() && pos >= 0 && pos < restartToMs && k.lastPos-pos > restartBackMs && (p.status() == Playing || pos == 0) {
		// A short fall back near the start, where every poll is the
		// player's own position. Playing, it may be a pause: the player's
		// position runs about 0.5 s ahead while it plays and falls back
		// as much when it pauses, even a poll before it says paused. So
		// the next poll decides. Paused, a restart sets the position to 0
		// itself. A pause lands there only at the very start of a track,
		// which a restart then takes whole.
		if p.status() == Playing {
			k.fell = k.lastPos - pos
		} else {
			out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
		}
	} else if fell > seekSlackMs && !info.Empty() {
		// The fall was paused at once: the track bar's, as a fall that
		// far always was.
		out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
	} else if dated {
		// A dated report is measured against the last one, not against
		// the wall clock: a player may tell its status up to 10 s late
		// and its position only every 4.5 s.
		if moved, elapsed, ok := k.sinceReport(p, info); fresh && ok {
			const slack = seekSlackMs * time.Millisecond
			switch d := moved - elapsed; {
			case p.reportPos < restartToMs*time.Millisecond && -moved > restartBackMs*time.Millisecond:
				// Back to its start, the item started over, however
				// little it had played: a track paused as it began
				// and played again from the start is recorded.
				out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
			case (d > slack || d < -slack) && (moved > slack || moved < -slack):
				// A playing item moves on as far as the time between
				// two reports, and a paused one stays put: any other
				// move is the track bar's.
				out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
			}
		}
	} else if expected := k.expected(p); !info.Empty() && pos >= 0 && expected >= 0 {
		if d := pos - expected; d > seekSlackMs || d < -seekSlackMs {
			out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
		}
	}
	if fresh {
		k.noteReport(p, info)
	}
	if pos >= 0 {
		k.lastPos, k.lastAt = pos, p.at
	}
	if st := p.status(); st != k.status {
		k.status = st
		out = append(out, Event{Kind: StatusChanged, Status: st, PositionMs: pos})
	}
	return append(out, k.volumeChange(p)...)
}
