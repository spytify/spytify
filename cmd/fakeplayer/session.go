package main

import (
	"time"

	"github.com/spytify/spytify/internal/meta"
)

// What a player tells its media session (Windows), from the events the
// fake player makes: what plays, the timeline, and whether it plays. Kept
// apart from the Windows calls, so that it is tested on every OS.

type reportKind int

const (
	// reportDisplay is what plays: title, artists, album, cover. An empty
	// track clears it.
	reportDisplay reportKind = iota
	// reportTimeline is where the player is in the item, and its length.
	// Windows dates it when it is published.
	reportTimeline
	// reportStatus is playing, paused or stopped.
	reportStatus
)

// sessionReport is one update of the media session.
type sessionReport struct {
	kind       reportKind
	track      meta.TrackInfo
	status     meta.Status
	positionMs int64
	lengthMs   int64
}

// mediaState follows the player's events, to tell where it is at any
// moment.
type mediaState struct {
	track  meta.TrackInfo
	status meta.Status
	// The player was at posMs at since, and moves on from there while it
	// plays.
	posMs int64
	since time.Time
}

// positionMs is where the player is at now, within the item's length.
func (s *mediaState) positionMs(now time.Time) int64 {
	p := s.posMs
	if s.status == meta.Playing && !s.since.IsZero() {
		p += now.Sub(s.since).Milliseconds()
	}
	if l := s.track.LengthMs; l > 0 && p > l {
		p = l
	}
	return max(p, 0)
}

func (s *mediaState) timeline(now time.Time) sessionReport {
	return sessionReport{kind: reportTimeline, positionMs: s.positionMs(now), lengthMs: s.track.LengthMs}
}

// next turns ev, heard at now, into the session's updates, in the order
// they are published. A player that tells it at once: what plays first,
// then where it is. A new status comes with the position it starts from,
// published first, so the session never plays on from a stale position.
func (s *mediaState) next(ev meta.Event, now time.Time) []sessionReport {
	switch ev.Kind {
	case meta.TrackChanged:
		s.posMs, s.since = 0, now
		if ev.Restart && !ev.Track.Empty() {
			// The same item from its start: only the position moves.
			s.track = ev.Track
			return []sessionReport{s.timeline(now)}
		}
		s.track = ev.Track
		return []sessionReport{{kind: reportDisplay, track: ev.Track}, s.timeline(now)}
	case meta.Seeked:
		s.posMs, s.since = max(ev.PositionMs, 0), now
		return []sessionReport{s.timeline(now)}
	case meta.StatusChanged:
		if ev.PositionMs >= 0 {
			s.posMs = ev.PositionMs
		} else {
			s.posMs = s.positionMs(now)
		}
		s.since, s.status = now, ev.Status
		return []sessionReport{s.timeline(now), {kind: reportStatus, status: ev.Status}}
	}
	return nil
}
