package fake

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
// timeline's "media_session" block says it: both fake players read it.
// cmd/fakeplayer publishes the session through Windows; without a block it
// tells it the player's own way, as the captures of
// internal/meta/testdata/smtc-order-*.txt show it. The in-recorder player
// plays a block through the poller and tracker of the Windows watch, on
// every OS (sessionSink); without one it tells each change at once. A block
// says the whole way: what it leaves out is told straight, at once.

const (
	RestartObey = "obey"
	// RestartEcho answers a seek to 0 with a report at 0, and plays on:
	// the next report says where the player still is.
	RestartEcho = "echo"
	// RestartRefuse answers a seek to 0 with nothing.
	RestartRefuse = "refuse"
)

// Behavior is a timeline's "media_session" block. Its first fields are
// played by both fake players; the others by cmd/fakeplayer alone, through
// Windows, but for NoTimeline and NoPlaybackInfo, which only the in-recorder
// player plays. Video is played by both, but only the in-recorder player
// tells a video's track first, and its start late.
type Behavior struct {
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
	// the in-recorder fake player plays them. Their times are of the
	// timeline's audio, lead-in included.
	NoTimeline     []Moment `json:"no_timeline"`
	NoPlaybackInfo []Moment `json:"no_playback_info"`
	// Video plays each item's music video (Item.Video) in its place, as the
	// player's video mode did on 2027-01-01: the session names the video,
	// maybe its track first (Video.TrackFirstMs). A video starts
	// VideoStartMs after its item: its sound stands meanwhile, the player
	// having no audio session, and the session dates its position at 0:00
	// with the track's length; the video's comes when it starts (measured:
	// 260 to 1200 ms, 10 starts). After a seek forward, the track's length
	// is told again for VideoSeekMs (120 and 270 ms; not after the seek
	// back, nor a restart).
	Video        bool  `json:"video"`
	VideoStartMs int64 `json:"video_start_ms"`
	VideoSeekMs  int64 `json:"video_seek_ms"`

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

	// Capture, when set, is a capture of the real player's media session
	// (debug.media_session_capture), relative to the timeline: the
	// in-recorder fake player gives its reads as they were, at the same
	// times of the audio, in place of its own reports, read when the
	// capture read them, and the fields above but Restart do nothing there. CaptureFromMs is the time after the
	// capture's first read that starts the timeline's audio. cmd/fakeplayer
	// plays the items alone: Windows dates what a session is told itself.
	// internal/tools/sessiontimeline writes both, with the items.
	Capture       string `json:"capture"`
	CaptureFromMs int64  `json:"capture_from_ms"`
}

// Moment is a while from a time of the timeline's audio.
type Moment struct {
	AtMs  int64 `json:"at_ms"`
	ForMs int64 `json:"for_ms"`
}

// PlayerBehavior is the player's way on the PC of the captures: the
// timeline 120 to 250 ms before the title, a report every 4.5 s, a resume
// told 260 to 290 ms after the sound.
func PlayerBehavior() Behavior {
	return Behavior{ReportEveryMs: 4500, TitleLagMs: 150, ResumeLagMs: 280, LateRepeat: true}
}

// LoadBehavior reads the "media_session" block of the timeline at path:
// the player's way when it has none.
func LoadBehavior(path string) (Behavior, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Behavior{}, err
	}
	b, ok, err := parseBehavior(data)
	if err != nil {
		return b, fmt.Errorf("%s: %w", path, err)
	}
	if !ok {
		return PlayerBehavior(), nil
	}
	return b, nil
}

// parseBehavior reads the "media_session" block of a timeline's JSON; ok
// is false when it has none. An unknown field in the block is an error.
func parseBehavior(data []byte) (b Behavior, ok bool, err error) {
	var tl struct {
		MediaSession json.RawMessage `json:"media_session"`
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		return b, false, err
	}
	if tl.MediaSession == nil {
		return b, false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(tl.MediaSession))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&b); err != nil {
		return b, true, fmt.Errorf("media_session: %w", err)
	}
	if !slices.Contains([]string{"", RestartObey, RestartEcho, RestartRefuse}, b.Restart) {
		return b, true, fmt.Errorf("media_session: restart %q is none of obey, echo, refuse", b.Restart)
	}
	for _, v := range []int64{b.ReportEveryMs, b.TitleLagMs, b.TimelineLagMs, b.StatusLagMs, b.SessionLagMs, b.ResumeLagMs, b.CoverLagMs, b.CaptureFromMs, b.VideoStartMs, b.VideoSeekMs} {
		if v < 0 {
			return b, true, fmt.Errorf("media_session: a time is negative")
		}
	}
	return b, true, nil
}

func ms(n int64) time.Duration { return time.Duration(n) * time.Millisecond }

// ReportKind is what a report of the media session updates.
type ReportKind int

const (
	// ReportDisplay is what plays: title, artists, album, cover. An empty
	// track clears it.
	ReportDisplay ReportKind = iota
	// ReportTimeline is where the player is in the item, and its length.
	// Windows dates it when it is published.
	ReportTimeline
	// ReportStatus is playing, paused or stopped.
	ReportStatus
)

// SessionReport is one update of the media session.
type SessionReport struct {
	Kind       ReportKind
	Track      meta.TrackInfo
	Status     meta.Status
	PositionMs int64
	LengthMs   int64
}

// mediaState follows the player's events, to tell where it is at any
// moment.
type mediaState struct {
	track  meta.TrackInfo
	status meta.Status
	// The player was at posMs at since, and moves on from there while it
	// plays. A since still to come holds it at posMs until then: an item
	// that stalls (stall_ms) is named that long before its position moves.
	posMs int64
	since time.Time
}

// positionMs is where the player is at now, within the item's length.
func (s *mediaState) positionMs(now time.Time) int64 {
	p := s.posMs
	if s.status == meta.Playing && !s.since.IsZero() && now.After(s.since) {
		p += now.Sub(s.since).Milliseconds()
	}
	if l := s.track.LengthMs; l > 0 && p > l {
		p = l
	}
	return max(p, 0)
}

// timeline is where the player is at now, as a report.
func (s *mediaState) timeline(now time.Time) SessionReport {
	return SessionReport{Kind: ReportTimeline, PositionMs: s.positionMs(now), LengthMs: s.track.LengthMs}
}

// apply takes ev, heard at now.
func (s *mediaState) apply(ev meta.Event, now time.Time) {
	switch ev.Kind {
	case meta.TrackChanged:
		s.track, s.posMs, s.since = ev.Track, 0, now
	case meta.Seeked:
		s.posMs, s.since = max(ev.PositionMs, 0), now
	case meta.StatusChanged:
		if ev.PositionMs >= 0 {
			s.posMs = ev.PositionMs
		} else {
			s.posMs = s.positionMs(now)
		}
		s.since, s.status = now, ev.Status
	}
}

// due is a report to publish at a time.
type due struct {
	at time.Time
	r  SessionReport
	// now computes a timeline report at the time it is published, as
	// the player reads its position then; otherwise r is published as it
	// is.
	now bool
}

// Reporter decides what the media session is told, and when, from what
// the player makes heard. It is driven by one goroutine, with the time
// given: Heard for each event, then Take at Next.
type Reporter struct {
	b     Behavior
	truth mediaState
	queue []due
	grid  time.Time // the next dated report; zero for none
	// timelineAt is when the item's timeline is told: until then, the
	// dated reports wait.
	timelineAt time.Time
	// last is the item last heard, to tell a repeat.
	last meta.TrackInfo
	// holds is how long each item, by its id, stands at 0:00 once named,
	// saying it plays: its stall_ms, which only the in-recorder player
	// tells its session (sessionSink). A seek, or a pause meanwhile, ends it.
	holds map[string]time.Duration
	// videos are the items played as their video (Behavior.Video), by id:
	// their track, which only the in-recorder player tells (sessionSink).
	videos map[string]videoOf
	// trackLengthMs is the length the timeline tells until trackUntil: a
	// video's track's, while the video's is still to come.
	trackLengthMs int64
	trackUntil    time.Time
}

// videoOf is an item played as its video: its track, named firstMs before
// the video.
type videoOf struct {
	track   meta.TrackInfo
	firstMs int64
}

// NewReporter starts a reporter at start, its first dated report one
// period after.
func NewReporter(b Behavior, start time.Time) *Reporter {
	r := &Reporter{b: b}
	if b.ReportEveryMs > 0 {
		r.grid = start.Add(ms(b.ReportEveryMs))
	}
	return r
}

func (r *Reporter) add(at time.Time, rep SessionReport) {
	r.queue = append(r.queue, due{at: at, r: rep})
}

func (r *Reporter) addTimeline(at time.Time) {
	r.queue = append(r.queue, due{at: at, r: SessionReport{Kind: ReportTimeline}, now: true})
}

// started tells the item t, which started at now: its title, its cover and
// its timeline, each at its lag. A video's track comes first.
func (r *Reporter) started(t meta.TrackInfo, now time.Time) {
	title := now.Add(ms(r.b.TitleLagMs))
	if v, ok := r.videos[t.ID]; ok {
		if v.firstMs > 0 {
			r.add(title, SessionReport{Kind: ReportDisplay, Track: v.track})
			title = title.Add(ms(v.firstMs))
		}
		if r.truth.since.After(now) {
			// It stands at 0:00 until the video starts.
			r.trackLate(v.track.LengthMs, r.truth.since)
		}
	}
	if cover := now.Add(ms(r.b.CoverLagMs)); cover.After(title) && t.ArtURL != "" {
		bare := t
		bare.ArtURL = ""
		r.add(title, SessionReport{Kind: ReportDisplay, Track: bare})
		title = cover
	}
	r.add(title, SessionReport{Kind: ReportDisplay, Track: t})
	r.timelineAt = now.Add(ms(r.b.TimelineLagMs))
	r.addTimeline(r.timelineAt)
}

// Heard takes an event the player made heard at now.
func (r *Reporter) Heard(ev meta.Event, now time.Time) {
	if ev.Kind == meta.TrackChanged && !ev.Restart && ev.Track.ID != "" && ev.Track.ID == r.truth.track.ID {
		// The same item under another name (rename_at_ms): the session
		// shows the name, and its timeline goes on, as the player's did
		// with an ad (#1132).
		r.truth.track, r.last = ev.Track, ev.Track
		r.add(now, SessionReport{Kind: ReportDisplay, Track: ev.Track})
		return
	}
	was, from := r.truth.status, r.truth.positionMs(now)
	r.truth.apply(ev, now)
	switch ev.Kind {
	case meta.TrackChanged:
		hold := r.holds[ev.Track.ID]
		if _, ok := r.videos[ev.Track.ID]; ok && !ev.Restart {
			hold += ms(r.b.VideoStartMs)
		}
		if ev.PositionMs == 0 {
			// Named at its start, it may stand there a while first.
			r.truth.since = now.Add(hold)
		}
		t := ev.Track
		repeat := !ev.Restart && !t.Empty() && t.Title == r.last.Title && t.LengthMs == r.last.LengthMs
		if !t.Empty() {
			r.last = t
		}
		if !ev.Restart {
			// Another item: a video's track is done with.
			r.trackUntil = time.Time{}
		}
		switch {
		case t.Empty():
			r.timelineAt = now
			r.add(now, SessionReport{Kind: ReportDisplay})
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
		if v, ok := r.videos[r.truth.track.ID]; ok && ev.PositionMs > from {
			r.trackLate(v.track.LengthMs, now.Add(ms(r.b.VideoSeekMs)))
		}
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
			r.add(at.Add(ms(r.b.StatusLagMs)), SessionReport{Kind: ReportStatus, Status: ev.Status})
		}
	}
}

// trackLate tells lengthMs, a video's track's, until the video's length
// comes at until.
func (r *Reporter) trackLate(lengthMs int64, until time.Time) {
	r.trackLengthMs, r.trackUntil = lengthMs, until
	r.addTimeline(until)
}

// timeline is where the player is at now, as a report: with the length of
// a video's track while the video's is still to come.
func (r *Reporter) timeline(now time.Time) SessionReport {
	t := r.truth.timeline(now)
	if now.Before(r.trackUntil) {
		t.LengthMs = r.trackLengthMs
	}
	return t
}

// PositionMs is where the player is at now.
func (r *Reporter) PositionMs(now time.Time) int64 { return r.truth.positionMs(now) }

// Echo answers a seek to 0 that the player does not follow: a report at
// 0, which the next one takes back.
func (r *Reporter) Echo(now time.Time) {
	r.add(now, SessionReport{Kind: ReportTimeline, PositionMs: 0, LengthMs: r.truth.track.LengthMs})
}

// Snapshot is everything the session is to show now: what plays, where,
// and whether it plays. A session published late starts with it.
func (r *Reporter) Snapshot(now time.Time) []SessionReport {
	return []SessionReport{{Kind: ReportDisplay, Track: r.truth.track}, r.truth.timeline(now), {Kind: ReportStatus, Status: r.truth.status}}
}

// Next is when the next report is due; zero when none is.
func (r *Reporter) Next() time.Time {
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

// Take gives the reports due by now, in the order of their times, and of
// their making for the same time. Positions are as of now: the session is
// told them now.
func (r *Reporter) Take(now time.Time) []SessionReport {
	var out []SessionReport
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
				out = append(out, r.timeline(now))
				if r.b.StatusWithReports {
					out = append(out, SessionReport{Kind: ReportStatus, Status: r.truth.status})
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
			d.r = r.timeline(now)
		}
		out = append(out, d.r)
	}
}

// Describe says how the session is told, for the output.
func Describe(b Behavior) string {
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
	if b.Video {
		s = append(s, "each item's video in its place, named at once")
	}
	if b.StatusWithReports && b.ReportEveryMs > 0 {
		s = append(s, "the status only with the reports")
	}
	if b.LateRepeat && b.ReportEveryMs > 0 {
		s = append(s, "a repeat told with the next report")
	}
	switch b.Restart {
	case RestartEcho:
		s = append(s, "a seek to 0 told and not made")
	case RestartRefuse:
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
