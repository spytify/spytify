package meta

import (
	"errors"
	"time"

	"github.com/spytify/spytify/pkg/proto"
)

// SessionRead is one read of a Windows media session: what plays, where
// the player last said it was in it and when, and whether it plays.
type SessionRead struct {
	// Status is playing, paused or stopped.
	Status string
	// Position is where the player said it was at Updated, its last
	// report of its timeline.
	Position time.Duration
	Updated  time.Time
	Length   time.Duration

	Title, Artist, Album, AlbumArtist string
	TrackNumber                       int
	// Thumbnail reads the cover the session shows; nil when it has none.
	Thumbnail func() ([]byte, error)

	// NoTimeline and NoPlaybackInfo are a session that answers the read
	// with nothing of the player, as Windows sometimes does (#933, #967).
	NoTimeline, NoPlaybackInfo bool
}

// SessionWatch turns reads of a player's media session into events, as the
// watch does on Windows, through the same poller and tracker. The fake
// player plays through it on every OS, so that what the media session says
// is judged as it is on Windows.
type SessionWatch struct {
	poller  smtcPoller
	tracker *pollTracker
	gap     noTimeline
	ask     restartAsk
}

// NewSessionWatch starts a watch with no read yet.
func NewSessionWatch() *SessionWatch {
	w := &SessionWatch{}
	// SMTC lengths are whole milliseconds.
	w.tracker = &pollTracker{unit: "ms", ask: &w.ask}
	return w
}

// Read takes the read made at now, nil when the player has no session,
// and gives the events it makes. now is the read's time: reads come in its
// order.
func (w *SessionWatch) Read(now time.Time, r *SessionRead) []Event {
	poll := w.poller.poll(readAnswer{r}, []string{"player"}, now)
	var evs []Event
	if !poll.skip {
		evs = w.tracker.next(poll)
	}
	if e, ok := w.gap.next(poll, now); ok {
		evs = append(evs, e)
	}
	return evs
}

// Sent tells the watch that Spytify sent cmd to the player at now, as the
// Windows watch is told: a restart it asks for is then looked for.
func (w *SessionWatch) Sent(cmd proto.PlayerCmd, now time.Time) {
	if cmd == proto.CmdRestart {
		w.ask.arm(now)
	}
}

// readAnswer is the media session API answering one read with r.
type readAnswer struct{ r *SessionRead }

func (a readAnswer) session([]string) (*smtcSession, error) {
	r := a.r
	if r == nil {
		return nil, nil
	}
	s := &smtcSession{
		App: "fakeplayer", Status: r.Status, Position: r.Position, Updated: r.Updated, Length: r.Length,
		Title: r.Title, Artist: r.Artist, Album: r.Album, AlbumArtist: r.AlbumArtist, TrackNumber: r.TrackNumber,
		Thumbnail: r.Thumbnail,
	}
	switch {
	case r.NoTimeline:
		return s, errNoTimeline
	case r.NoPlaybackInfo:
		return s, errNoPlaybackInfo
	}
	return s, nil
}

func (readAnswer) control([]string, proto.PlayerCmd) error { return errors.ErrUnsupported }
func (readAnswer) answers() error                          { return nil }
func (readAnswer) apps() ([]string, error)                 { return []string{"fakeplayer"}, nil }
