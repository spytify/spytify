package fake

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/tag"
	"github.com/spytify/spytify/pkg/proto"
)

// readEvery is how often the Windows watch reads the media session.
const readEvery = 250 * time.Millisecond

// sessionEpoch is the stream's time 0: any date does, as long as every run
// has the same.
var sessionEpoch = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

// sessionSink is the in-recorder player's media session. What the player
// makes heard is told to the session as the timeline's "media_session"
// block says (Reporter), and the recorder hears it through the poller and
// tracker of the Windows watch (meta.SessionWatch), which read it every
// 250 ms. Its time is the stream's: each chunk moves it on by its length,
// and a pause or a gap by its own, so a run faster than real time hears
// the same events at the same places of the audio.
type sessionSink struct {
	inner Sink
	b     Behavior

	mu    sync.Mutex
	rep   *Reporter
	watch *meta.SessionWatch
	// now is the stream's time; next is when the session is read next.
	now, next time.Time
	open      bool
	shown     shown
	// replay, when the block has a capture, gives the reads.
	replay *replay
}

// shown is what the session shows: what a read of it gives.
type shown struct {
	track           meta.TrackInfo
	status          meta.Status
	posMs, lengthMs int64
	updated         time.Time
}

// newSessionSink is tl's media session, as its block says. An item that
// stalls (stall_ms) is told as named that long before its position moves:
// the session says 0:00 meanwhile, while the player plays zeros. An item
// played as its video tells its track first (Behavior.Video).
func newSessionSink(inner Sink, tl *Timeline) *sessionSink {
	rep := NewReporter(*tl.session, sessionEpoch)
	rep.holds, rep.videos = map[string]time.Duration{}, map[string]videoOf{}
	for i, it := range tl.Items {
		if it.StallMs > 0 {
			rep.holds[it.ID] = ms(it.StallMs)
		}
		if v := tl.video(i); v != nil {
			rep.videos[it.ID] = videoOf{track: trackInfo(it), firstMs: v.TrackFirstMs}
		}
	}
	return &sessionSink{
		inner: inner, b: *tl.session,
		rep: rep, watch: meta.NewSessionWatch(),
		replay: tl.replay,
		now:    sessionEpoch, next: sessionEpoch,
	}
}

func (s *sessionSink) Chunk(ctx context.Context, c capture.Chunk) error {
	if err := s.readUntil(ctx, s.time()); err != nil {
		return err
	}
	if err := s.inner.Chunk(ctx, c); err != nil {
		return err
	}
	d := time.Duration(c.Format.MsFromFrames(int64(len(c.Data)/c.Format.FrameBytes()))) * time.Millisecond
	s.mu.Lock()
	s.now = s.now.Add(d)
	s.mu.Unlock()
	return nil
}

func (s *sessionSink) Event(_ context.Context, e meta.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.rep.Heard(e, s.now)
	return nil
}

func (s *sessionSink) Idle(ctx context.Context, d time.Duration) error {
	s.mu.Lock()
	end := s.now.Add(d)
	s.mu.Unlock()
	if err := s.readUntil(ctx, end); err != nil {
		return err
	}
	s.mu.Lock()
	s.now = end
	s.mu.Unlock()
	return nil
}

// flush reads the session a while longer once the player is done, so that
// what it said last is heard.
func (s *sessionSink) flush(ctx context.Context) error {
	return s.Idle(ctx, 2*time.Second)
}

func (s *sessionSink) time() time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.now
}

// sent is a command Spytify sends the player, and whether the player hears
// it. A restart is looked for, as the Windows watch looks for one it asked
// for; a player that echoes a seek to 0, or refuses it, does not hear it.
func (s *sessionSink) sent(cmd string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if cmd != string(proto.CmdRestart) {
		return true
	}
	s.watch.Sent(proto.CmdRestart, s.now)
	switch s.b.Restart {
	case RestartEcho:
		s.rep.Echo(s.now)
		return false
	case RestartRefuse:
		return false
	}
	return true
}

// readUntil reads the session at each of its reads up to end, the session
// told each report when it is due, and hands on the events the reads make.
func (s *sessionSink) readUntil(ctx context.Context, end time.Time) error {
	for {
		s.mu.Lock()
		if s.next.After(end) {
			s.mu.Unlock()
			return nil
		}
		at := s.next
		s.next = s.next.Add(readEvery)
		if s.replay != nil {
			s.next = s.replay.next(at, readEvery)
		}
		s.publishUntil(at)
		evs := s.watch.Read(at, s.read(at))
		s.mu.Unlock()
		for _, e := range evs {
			if err := s.inner.Event(ctx, e); err != nil {
				return err
			}
		}
	}
}

// publishUntil tells the session each report due by t, dated when it is
// due: Windows dates a timeline when it is told.
func (s *sessionSink) publishUntil(t time.Time) {
	opens := sessionEpoch.Add(ms(s.b.SessionLagMs))
	for {
		due := s.rep.Next()
		if !s.open && !s.b.NoSession && !opens.After(t) && (due.IsZero() || opens.Before(due)) {
			s.open = true
			s.show(s.rep.Snapshot(opens), opens)
			continue
		}
		if due.IsZero() || due.After(t) {
			return
		}
		if reports := s.rep.Take(due); s.open {
			s.show(reports, due)
		}
	}
}

func (s *sessionSink) show(reports []SessionReport, at time.Time) {
	for _, r := range reports {
		switch r.Kind {
		case ReportDisplay:
			s.shown.track = r.Track
		case ReportTimeline:
			s.shown.posMs, s.shown.lengthMs, s.shown.updated = r.PositionMs, r.LengthMs, at
		case ReportStatus:
			s.shown.status = r.Status
		}
	}
}

// read is what a read of the session gives at t: nil when there is none.
func (s *sessionSink) read(t time.Time) *meta.SessionRead {
	if s.replay != nil {
		return s.replay.at(t)
	}
	if !s.open {
		return nil
	}
	sh := s.shown
	status := strings.ToLower(string(sh.status))
	if status == "" {
		status = "stopped"
	}
	r := &meta.SessionRead{
		Status:   status,
		Position: ms(sh.posMs), Updated: sh.updated, Length: ms(sh.lengthMs),
		Title: sh.track.Title, Artist: strings.Join(sh.track.Artists, ", "), Album: sh.track.Album,
		AlbumArtist: strings.Join(sh.track.AlbumArtists, ", "), TrackNumber: sh.track.TrackNumber,
	}
	if u := sh.track.ArtURL; u != "" {
		// The cover it shows, as the player's session gives it.
		r.Thumbnail = func() ([]byte, error) {
			data, _, err := tag.FetchCover(context.Background(), nil, u)
			return data, err
		}
	}
	at := t.Sub(sessionEpoch)
	r.NoTimeline = within(s.b.NoTimeline, at)
	r.NoPlaybackInfo = within(s.b.NoPlaybackInfo, at)
	return r
}

// within says whether at, a time of the timeline's audio, is in one of
// moments.
func within(moments []Moment, at time.Duration) bool {
	for _, m := range moments {
		if at >= ms(m.AtMs) && at < ms(m.AtMs+m.ForMs) {
			return true
		}
	}
	return false
}
