package meta

import (
	"time"
)

// sinceReport is how far a fresh dated report of info moved from the last
// one, and how much time passed between the two. ok is false when the last
// report was of another item, or there was none.
func (k *pollTracker) sinceReport(p playerPoll, info TrackInfo) (moved, elapsed time.Duration, ok bool) {
	if k.lastReport.IsZero() || info.Empty() || !equalInfo(info, k.lastReportOf) {
		return 0, 0, false
	}
	return p.reportPos - k.lastReportPos, p.reported.Sub(k.lastReport), true
}

// noteReport keeps p's dated report, of info, as the measure of the next.
func (k *pollTracker) noteReport(p playerPoll, info TrackInfo) {
	if !p.reported.IsZero() {
		k.lastReport, k.lastReportPos, k.lastReportOf = p.reported, p.reportPos, info
	}
}

// timelineAhead is a dated report of the next item's timeline come before
// its title: the last item's title, or the one the player last reported it
// under if it renamed it in place, another length, from its start. The
// change waits for the title, up to titleWaitMs.
func (k *pollTracker) timelineAhead(p playerPoll, info TrackInfo, fresh bool) bool {
	if p.reported.IsZero() || info.Empty() || !sameItem(info, k.last) && !sameItem(info, k.lastReportOf) || info.LengthMs <= 0 || k.last.LengthMs <= 0 || info.LengthMs == k.last.LengthMs {
		k.ahead = time.Time{}
		return false
	}
	if k.ahead.IsZero() {
		if !fresh || p.reportPos >= restartToMs*time.Millisecond {
			return false
		}
		k.ahead, k.aheadFrom = p.at, k.lastPos
	}
	return true
}

// titleAhead is another title with the last item's length, at a position
// that goes on from the last item's. At the last item's end, it is the next
// item's title come before its timeline (#962). Before its end, it is the
// same item under another name: an ad the player renamed to the next
// track's title played on to its own end, with its own length (#1132).
func (k *pollTracker) titleAhead(info TrackInfo, pos, expected int64, dated bool) bool {
	if !dated || info.Empty() || k.last.Empty() || sameItem(info, k.last) || info.LengthMs <= 0 || info.LengthMs != k.last.LengthMs || expected < 0 || pos < 0 {
		return false
	}
	d := pos - expected
	return d <= seekSlackMs && d >= -seekSlackMs
}
