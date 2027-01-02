package meta

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// smtcSession is one read of the target's media session.
type smtcSession struct {
	// App is the session's app id.
	App string
	// Status is playing, paused or stopped.
	Status string
	// Position is where the player was at Updated, its last report.
	Position time.Duration
	Updated  time.Time
	Length   time.Duration

	Title, Artist, Album, AlbumArtist string
	TrackNumber                       int
	// Thumbnail reads the cover; nil when the session has none. It reads
	// this session's cover only until the next read.
	Thumbnail func() ([]byte, error)
}

// smtcAPI is Windows' media session API (SMTC), which the player
// publishes what it plays to. Tests replace it.
type smtcAPI interface {
	// session reads the first session whose app id, which holds the
	// executable or package name, contains one of names; nil when none does.
	session(names []string) (*smtcSession, error)
	// control sends cmd to that session: ErrNoPlayer when there is none,
	// errRefused when the player said no.
	control(names []string, cmd proto.PlayerCmd) error
	// answers says whether the API gives its session manager.
	answers() error
	// apps gives the app id of every session there is.
	apps() ([]string, error)
}

var errRefused = errors.New("the player refused")

// errNoTimeline is a session that answers its timeline with nothing: the
// player is there, but says nothing of where it is for a moment.
var errNoTimeline = errors.New("the session has no timeline")

// errNoPlaybackInfo is a session that answers its playback info with
// nothing: as with no timeline, the player is there but says nothing of
// itself for a moment (#967).
var errNoPlaybackInfo = errors.New("the session has no playback info")

// openSMTC gives the media session API; tests replace it.
var openSMTC = newSMTCAPI

// SMTC reads what plays on Windows through the media session API.
type SMTC struct {
	Interval time.Duration
	Logf     func(format string, args ...any)
	// Mixer is the player's volume in the Windows audio sessions; the
	// media session API has none of its own. Volumes gives it each time it
	// changes while the capture runs: the watch reads it from there, so it
	// starts no process of its own.
	Mixer interface {
		Volume() (float64, error)
		SetVolume(v float64) error
		Volumes() <-chan float64
	}
	// Running says whether the player's process runs: one with no media
	// session then tells Windows nothing of what it plays. Nil, a missing
	// session is never said.
	Running func() bool
	// Capture names the file each read of the session is written to,
	// debug.media_session_capture's; "" (or nil) writes none. It is asked
	// at each read, so the setting takes effect at once.
	Capture func() string

	mu    sync.Mutex
	names []string
	ask   restartAsk
}

func NewSMTC() *SMTC { return &SMTC{} }

// Target sets the player; its process names find its media session.
func (m *SMTC) Target(t target.Target) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.names = nil
	for _, n := range t.ProcessNames {
		if n = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(n)), ".exe"); n != "" {
			m.names = append(m.names, n)
		}
	}
}

func (m *SMTC) current() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.names...)
}

// Watch reads the session at each interval and reports changes.
func (m *SMTC) Watch(ctx context.Context, t target.Target) (<-chan Event, error) {
	m.Target(t)
	names := m.current()
	if len(names) == 0 {
		return nil, ErrNoPlayer
	}
	api, err := openSMTC()
	if err != nil {
		return nil, err
	}
	if m.Capture != nil {
		api = captureAPI{smtcAPI: api, c: &sessionCapture{path: m.Capture, logf: m.Logf, now: time.Now}}
	}
	interval := m.Interval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	out := make(chan Event, 64)
	if m.Mixer != nil {
		go watchMixer(ctx, m.Mixer.Volumes(), out)
	}
	// SMTC lengths are whole milliseconds.
	tracker := &pollTracker{unit: "ms", ask: &m.ask}
	go func() {
		var p smtcPoller
		tick := time.NewTicker(interval)
		defer tick.Stop()
		lastErr := ""
		var gap noTimeline
		var missing noSession
		for {
			now := time.Now()
			poll := p.poll(api, names, now)
			if poll.Error != lastErr {
				lastErr = poll.Error
				if poll.Error != "" && m.Logf != nil {
					m.Logf("now playing: %s", poll.Error)
				}
			}
			// A session with no timeline, or no playback info, says
			// nothing of the player: the tracker keeps what it knew until
			// the next read, rather than see the player gone and back in
			// the middle of a track.
			var evs []Event
			if !poll.skip {
				evs = tracker.next(poll)
			}
			if e, ok := gap.next(poll, now); ok {
				evs = append(evs, e)
			}
			if e, ok := missing.next(poll, now, m.Running, api.apps); ok {
				evs = append(evs, e)
			}
			for _, e := range evs {
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			}
			select {
			case <-tick.C:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}
