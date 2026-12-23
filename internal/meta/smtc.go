package meta

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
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

// SMTCAnswers says whether Windows' media session API answers: without
// it, nothing tells what plays.
func SMTCAnswers() error {
	api, err := openSMTC()
	if err != nil {
		return err
	}
	return api.answers()
}

// SMTCSessionOf says whether the player t names has a media session, with
// the app ids of the sessions there are. A player can run without one: it
// then tells Windows nothing of what it plays (#960).
func SMTCSessionOf(t target.Target) (bool, []string, error) {
	api, err := openSMTC()
	if err != nil {
		return false, nil, err
	}
	apps, err := api.apps()
	if err != nil {
		return false, nil, err
	}
	var m SMTC
	m.Target(t)
	names := m.current()
	return slices.ContainsFunc(apps, func(id string) bool { return sessionOf(id, names) }), apps, nil
}

// sessionOf says whether the session of app id is the player's: its app
// id, which holds the executable or package name, contains one of names.
func sessionOf(id string, names []string) bool {
	id = strings.ToLower(id)
	for _, name := range names {
		if name != "" && strings.Contains(id, name) {
			return true
		}
	}
	return false
}

// NoAppID says whether Windows lists a media session with no app id among
// the app ids of the sessions there are: no player's name can be found in
// it, so the player's own session may be that one (#965).
func NoAppID(apps []string) bool {
	return slices.ContainsFunc(apps, func(id string) bool { return strings.TrimSpace(id) == "" })
}

// SessionsText lists the app ids of the sessions there are, for the log and
// the checks: "none" without any, "(no app id)" for a session with none.
func SessionsText(apps []string) string {
	if len(apps) == 0 {
		return "none"
	}
	out := make([]string, len(apps))
	for i, id := range apps {
		if out[i] = id; strings.TrimSpace(id) == "" {
			out[i] = "(no app id)"
		}
	}
	return strings.Join(out, ", ")
}

var errRefused = errors.New("the player refused")

// errNoTimeline is a session that answers its timeline with nothing: the
// player is there, but says nothing of where it is for a moment.
var errNoTimeline = errors.New("the session has no timeline")

// errNoPlaybackInfo is a session that answers its playback info with
// nothing: as with no timeline, the player is there but says nothing of
// itself for a moment (#967).
var errNoPlaybackInfo = errors.New("the session has no playback info")

// noTimelineFor is how long a session with no timeline lasts before it is
// reported while still going on; tests shorten it.
var noTimelineFor = 10 * time.Second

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

// smtcPoller turns session reads into polls, in the shape the macOS poller
// gives, so pollTracker turns both into events. SMTC has no track id and
// reports the position as of its last update; the cover is a thumbnail,
// saved to a temporary file once per track.
type smtcPoller struct {
	lastKey, cover, coverFile, coverKey string
}

func (p *smtcPoller) poll(api smtcAPI, names []string, now time.Time) playerPoll {
	out := playerPoll{at: now}
	// A read that fails after finding the session still gives what it read.
	s, err := api.session(names)
	if err != nil {
		out.Error = err.Error()
	}
	if errors.Is(err, errNoTimeline) || errors.Is(err, errNoPlaybackInfo) {
		out.skip = true
		out.noTimeline = errors.Is(err, errNoTimeline)
		if s != nil {
			out.State, out.app = s.Status, s.App
		}
		return out
	}
	if s == nil {
		return out
	}
	out.Running = true
	out.State = s.Status
	out.reported, out.reportPos = s.Updated, s.Position
	pos := s.Position
	if s.Status == "playing" && !s.Updated.IsZero() {
		pos += now.Sub(s.Updated)
	}
	secs := max(0, pos.Seconds())
	out.Position = &secs
	if s.Title == "" {
		return out
	}
	key := s.Artist + "|" + s.Album + "|" + s.Title
	if key != p.lastKey {
		p.lastKey, p.cover, p.coverKey = key, "", ""
	}
	// The thumbnail often comes a moment after the title; a cover that
	// cannot be read is tried once per track and never costs the track.
	if p.cover == "" && s.Thumbnail != nil && p.coverKey != key {
		p.coverKey = key
		p.removeCover()
		if u, err := p.saveCover(s.Thumbnail); err != nil {
			out.Error = "cover: " + err.Error()
		} else {
			p.cover = u
		}
	}
	length := math.Round(float64(s.Length) / float64(time.Millisecond))
	out.Track = &polledTrack{
		Name: s.Title, Artist: s.Artist, Album: s.Album, AlbumArtist: s.AlbumArtist,
		Duration: &length, TrackNumber: s.TrackNumber, ArtworkURL: p.cover,
	}
	return out
}

func (p *smtcPoller) saveCover(read func() ([]byte, error)) (string, error) {
	data, err := read()
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "spytify-cover-")
	if err != nil {
		return "", err
	}
	p.coverFile = f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		p.removeCover()
		return "", err
	}
	if err := f.Close(); err != nil {
		p.removeCover()
		return "", err
	}
	return fileURL(p.coverFile), nil
}

func (p *smtcPoller) removeCover() {
	if p.coverFile != "" {
		os.Remove(p.coverFile)
		p.coverFile = ""
	}
}

// fileURL is path as a file URL: file:///C:/Users/... on Windows.
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}

// watchMixer reports the player's Volume Mixer slider, as the media session
// API has no volume: when first read and each time it changes. The capture
// helper reads it as it records and says when it changes; a helper started
// again says it once more, which is no change.
func watchMixer(ctx context.Context, volumes <-chan float64, out chan<- Event) {
	known, last := false, 0.0
	for {
		select {
		case v := <-volumes:
			if known && v == last {
				continue
			}
			known, last = true, v
			select {
			case out <- Event{Kind: VolumeChanged, Volume: v, PositionMs: -1}:
			case <-ctx.Done():
				return
			}
		case <-ctx.Done():
			return
		}
	}
}

func (m *SMTC) Control(cmd proto.PlayerCmd) error {
	switch cmd {
	case proto.CmdPlay, proto.CmdPause, proto.CmdNext, proto.CmdPrevious, proto.CmdRestart:
	default:
		return ErrUnsupported
	}
	names := m.current()
	if len(names) == 0 {
		return ErrNoPlayer
	}
	api, err := openSMTC()
	if err != nil {
		return err
	}
	if cmd == proto.CmdRestart {
		// Armed first: a poll may see the restart before the call
		// returns.
		m.ask.arm(time.Now())
	}
	err = api.control(names, cmd)
	if err != nil && cmd == proto.CmdRestart {
		m.ask.disarm()
	}
	switch {
	case errors.Is(err, ErrNoPlayer) && m.Running != nil && m.Running():
		if apps, aerr := api.apps(); aerr == nil && NoAppID(apps) {
			return ErrNoAppID
		}
		return ErrNoMediaSession
	case errors.Is(err, errRefused):
		return fmt.Errorf("the player refused %q", cmd)
	case err != nil:
		return err
	}
	return nil
}

func (m *SMTC) Volume() (float64, error) {
	if m.Mixer == nil {
		return 0, ErrUnsupported
	}
	return m.Mixer.Volume()
}

func (m *SMTC) SetVolume(v float64) error {
	if m.Mixer == nil {
		return ErrUnsupported
	}
	return m.Mixer.SetVolume(v)
}

// awaitFirst and awaitLast bound the wait between two looks at a call the
// player answers. The wait doubles from the first: most calls end within a
// few milliseconds, and looking every millisecond woke each poll a burst
// of times, four polls a second (#847).
const (
	awaitFirst = time.Millisecond
	awaitLast  = 16 * time.Millisecond
)

// nextAwait is the wait after d.
func nextAwait(d time.Duration) time.Duration { return min(d*2, awaitLast) }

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
