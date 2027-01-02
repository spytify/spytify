// Package model is the state of the spytify UI: what the screens show,
// built only from the core's results and events. It knows nothing of the
// toolkit, so every rule here is tested without a window.
package model

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/pkg/proto"
)

// Conn is the state of the connection to spytifyd.
type Conn int

const (
	Disconnected Conn = iota
	Connecting
	Connected
)

// RowStatus is where a track is in its life.
type RowStatus string

const (
	Recording RowStatus = lang.Recording
	Saving    RowStatus = lang.Saving
	Saved     RowStatus = lang.Saved
	Skipped   RowStatus = lang.Skipped
)

// Row is one track of the session list.
type Row struct {
	ID       string
	Artist   string
	Title    string
	Album    string
	LengthMs int64
	CoverURL string
	// SourceRate, SourceChannels and SourceBits describe the captured
	// stream, when known: track.started's source, then capture.format's
	// once the stream was made again in another format, its take ended or
	// not.
	SourceRate     int
	SourceChannels int
	SourceBits     int
	Started        time.Time
	Status         RowStatus
	Reason         proto.SkipReason
	// Path is the row's file: the one saved, or the one a track skipped as
	// already recorded has. RecordedBy is the take of this session whose
	// file that is, while it is still being saved.
	Path       string
	RecordedBy string
	// DurationMs is how long the row's file plays, or, for a take skipped,
	// how long it recorded: as long as Keep anyway's file would play.
	DurationMs int64
	Bytes      int64
	TaggedBy   string
	// Keepable is a take cut short or in low quality that can still be
	// saved (track.keep); Partial is one that was.
	Keepable bool
	Partial  bool
	// PauseFade is a take saved with the player's fades around a pause in
	// it, its name marked " (pause fade)".
	PauseFade bool
	// LowVolume is a take saved while the player's own volume was under
	// 100%, its name marked " (low volume)".
	LowVolume bool
	// Muted is a take saved with a gap where the player went silent
	// mid-track, its name marked " (muted)".
	Muted bool
	// PausedFor is how long the track was paused before the pause going on,
	// which began at PausedAt.
	PausedFor time.Duration
	PausedAt  time.Time
	// Encoding is where a take Saving is on its way to its file, from the
	// recorder's track.encoding; its Phase is empty until one came.
	Encoding Encoding
}

// Encoding is a take on its way to its file: waiting behind another, or
// in a pass of ffmpeg, the loudness one or the encode.
type Encoding struct {
	Phase   proto.EncodePhase
	Percent int
	// EtaS is how many seconds the pass still needs, -1 until known.
	EtaS int
	// StalledS is how long ffmpeg has not moved, in seconds.
	StalledS int
}

// StuckAfterS is how long ffmpeg goes without moving before a row says
// the encoder is stuck, and counts down to the recorder stopping it.
const StuckAfterS = 10

// Stoppable is a take the recorder said is on its way to its file: Stop
// gives it up.
func (r Row) Stoppable() bool { return r.Status == Saving && r.Encoding.Phase != "" }

// Stuck is a take whose ffmpeg has not moved for StuckAfterS.
func (r Row) Stuck() bool {
	return r.Stoppable() && r.Encoding.Phase != proto.PhaseWaiting && r.Encoding.StalledS >= StuckAfterS
}

// EncodingText is a take's chip on its way to its file: "Encoding · 29%
// · 1 min left", "Measuring loudness · 40%", "Encoder stuck · stops in
// 45 s", "Waiting to encode".
func (r Row) EncodingText() string {
	e := r.Encoding
	switch {
	case e.Phase == proto.PhaseWaiting:
		return lang.WaitingToEncode
	case r.Stuck():
		return fmt.Sprintf(lang.EncoderStuck, max(0, proto.EncodeStallS-e.StalledS))
	case e.Phase == proto.PhaseLoudness:
		return fmt.Sprintf(lang.MeasuringLoudness, e.Percent)
	case e.EtaS >= 0:
		return fmt.Sprintf(lang.EncodingLeft, e.Percent, TimeLeft(e.EtaS))
	}
	return fmt.Sprintf(lang.EncodingDone, e.Percent)
}

// HowFar is how far the encode of a take is, for the Quit dialog: "29%,
// about 1 min left", or "29%" until the time left is known.
func (r Row) HowFar() string {
	if e := r.Encoding; e.Phase == proto.PhaseEncode && e.EtaS >= 0 {
		return fmt.Sprintf(lang.EncodingHowFar, e.Percent, TimeLeft(e.EtaS))
	}
	return fmt.Sprintf(lang.EncodingPercent, r.Encoding.Percent)
}

// TimeLeft is s seconds as a row says them: "45 s" under a minute, then
// whole minutes, "2 min".
func TimeLeft(s int) string {
	if s < 60 {
		return fmt.Sprintf(lang.SecondsLeft, max(1, s))
	}
	return fmt.Sprintf(lang.MinutesLeft, (s+30)/60)
}

// StatusText is the chip label: "Saved", "Skipped: duplicate".
func (r Row) StatusText() string {
	if r.Status == Skipped && r.Reason == proto.SkipEncodeStopped {
		return fmt.Sprintf(lang.NotSavedFor, ReasonText(r.Reason))
	}
	if r.Stoppable() {
		return r.EncodingText()
	}
	if r.Status == Skipped && r.Reason != "" {
		return fmt.Sprintf(lang.SkippedFor, ReasonText(r.Reason))
	}
	if r.Status != Saved {
		return string(r.Status)
	}
	// Every mark a saved take carries, in the order its file name has
	// them: a take kept partial can have a pause fade or a mute too.
	var marks []string
	switch {
	case r.Partial && r.Reason == proto.SkipLowQuality:
		marks = append(marks, lang.LowQuality)
	case r.Partial:
		marks = append(marks, lang.Partial)
	}
	if r.PauseFade {
		marks = append(marks, lang.PauseFade)
	}
	if r.LowVolume {
		marks = append(marks, lang.LowVolume)
	}
	if r.Muted {
		marks = append(marks, lang.Muted)
	}
	if len(marks) == 0 {
		return string(r.Status)
	}
	return fmt.Sprintf(lang.SavedWith, strings.ToLower(strings.Join(marks, ", ")))
}

// IsAd says the row is an ad the session skipped.
func (r Row) IsAd() bool {
	return r.Status == Skipped && r.Reason == proto.SkipAd
}

// ReasonText says why a track was skipped: "too short", "already recorded".
func ReasonText(r proto.SkipReason) string {
	switch r {
	case proto.SkipDuplicate:
		return lang.ReasonDuplicate
	case proto.SkipTooShort:
		return lang.ReasonTooShort
	case proto.SkipAd:
		return lang.ReasonAd
	case proto.SkipIncomplete:
		return lang.ReasonIncomplete
	case proto.SkipSeeked:
		return lang.ReasonSeeked
	case proto.SkipLowQuality:
		return lang.ReasonLowQuality
	case proto.SkipSilent:
		return lang.ReasonSilent
	case proto.SkipEncodeStopped:
		return lang.ReasonStopped
	case proto.SkipLatePause:
		return lang.ReasonLatePause
	}
	return string(r)
}

// Totals are the session footer counts.
type Totals struct {
	Saved   int
	Skipped int
	Ads     int
	Bytes   int64
}

const maxLogs = 1000

// State is everything the screens render. A State returned by Snapshot is
// a copy the caller owns.
type State struct {
	Conn      Conn
	ConnError string
	Info      proto.CoreInfoResult
	HaveInfo  bool
	Session   proto.SessionState
	SessionID string
	// Playlist is the .m3u8 the session that ended wrote.
	Playlist string
	// EndedAtRecorded is the session that ended stopped at a track already
	// recorded.
	EndedAtRecorded bool
	Current         *Row
	Rows            []Row // newest first
	Level           proto.LevelEvent
	Target          proto.TargetStateEvent
	// TargetKnown is set once a target.state event arrived; until then
	// the core.info check is all there is.
	TargetKnown bool
	Settings    map[string]any
	Logs        []proto.LogEvent
	LastError   *proto.ErrorEvent

	// LastOutput is the output the recorder said last, kept once the
	// session ended, when Target.Output goes; PlayedTo names the last one
	// that was the player's own rather than the default output.
	LastOutput *proto.PlayerOutput
	PlayedTo   string
}

// Recording reports whether a session runs.
func (s State) Recording() bool { return s.Session != "" && s.Session != proto.StateIdle }

// Source is the row with the format captured last, the track playing's or
// else the newest one known, with the size of its samples.
func (s State) Source() (Row, bool) {
	if s.Current != nil && s.Current.SourceBits > 0 {
		return *s.Current, true
	}
	for _, r := range s.Rows {
		if r.SourceBits > 0 {
			return r, true
		}
	}
	return Row{}, false
}

func (r *Row) source(a proto.AudioSource) {
	r.SourceRate, r.SourceChannels, r.SourceBits = a.SampleRate, a.Channels, a.Bits
}

// Totals counts the session's rows.
func (s State) Totals() Totals {
	var t Totals
	rows := s.Rows
	if s.Current != nil {
		rows = append([]Row{*s.Current}, rows...)
	}
	for _, r := range rows {
		switch {
		case r.Status == Saved:
			t.Saved++
			t.Bytes += r.Bytes
		case r.IsAd():
			t.Ads++
			t.Skipped++
		case r.Status == Skipped:
			t.Skipped++
		}
	}
	return t
}

// Model holds the state and tells listeners when it changes.
type Model struct {
	mu        sync.Mutex
	s         State
	now       func() time.Time
	listeners []func()
	// levels hear the 10 Hz level events, which change nothing else; the
	// OnChange listeners do not, so the meter does not redraw the window.
	levels []func()
	// events hear each live event once applied, not the replayed ones.
	events []func(proto.Event)
	// cleared are the rows the user cleared; a replay of the core's recent
	// events must not bring them back.
	cleared map[string]bool
}

// New returns an empty, disconnected model.
func New() *Model {
	return &Model{s: State{Session: proto.StateIdle, Settings: map[string]any{}}, now: time.Now, cleared: map[string]bool{}}
}

// SetClock replaces the clock a track's elapsed time is read from, for the
// README's pictures, which show a track part way through.
func (m *Model) SetClock(now func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.now = now
}

// ClearRows empties the list of finished tracks; the current one stays.
func (m *Model) ClearRows() {
	m.update(func(s *State) {
		for _, r := range s.Rows {
			m.cleared[r.ID] = true
		}
		s.Rows = nil
	})
}

// Keeping shows a take cut short as saving once Keep anyway is pressed, or
// as skipped again when it could not be kept.
func (m *Model) Keeping(id string, keeping bool) {
	m.update(func(s *State) {
		m.edit(s, id, func(r *Row) {
			if keeping {
				r.Status, r.Keepable = Saving, false
			} else {
				r.Status = Skipped
			}
		})
	})
}

// OnChange registers fn, called after every change, outside the lock.
func (m *Model) OnChange(fn func()) {
	m.mu.Lock()
	m.listeners = append(m.listeners, fn)
	m.mu.Unlock()
}

func (m *Model) update(fn func(s *State)) {
	m.mu.Lock()
	fn(&m.s)
	listeners := append([]func(){}, m.listeners...)
	m.mu.Unlock()
	for _, l := range listeners {
		l()
	}
}

// Snapshot copies the state.
func (m *Model) Snapshot() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.s
	if s.Current != nil {
		c := *s.Current
		s.Current = &c
	}
	s.Rows = append([]Row(nil), s.Rows...)
	// The log lines are shared, not copied (#853): the model only ever adds
	// lines after its last one and drops old ones from the front, so no
	// line a snapshot holds changes. Capped, a line a reader appends goes to
	// a copy of its own.
	s.Logs = s.Logs[:len(s.Logs):len(s.Logs)]
	s.Settings = make(map[string]any, len(m.s.Settings))
	for k, v := range m.s.Settings {
		s.Settings[k] = v
	}
	if s.LastError != nil {
		e := *s.LastError
		s.LastError = &e
	}
	s.Info.Checks = append([]proto.Check(nil), s.Info.Checks...)
	return s
}

// Sizes counts the finished rows, which only ClearRows empties, the log
// lines, and the rows cleared, which a replay must not bring back, without
// copying them as Snapshot does.
func (m *Model) Sizes() (rows, logs, cleared int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.s.Rows), len(m.s.Logs), len(m.cleared)
}

// SetConn records the connection state; leaving Connected keeps what the
// screens show but marks it stale.
func (m *Model) SetConn(c Conn, err string) {
	m.update(func(s *State) { s.Conn, s.ConnError = c, err })
}

func (m *Model) SetInfo(info proto.CoreInfoResult) {
	m.update(func(s *State) { s.Info, s.HaveInfo = info, true })
}

// SetStatus applies a session.status snapshot.
func (m *Model) SetStatus(st proto.SessionStatusResult) {
	m.update(func(s *State) {
		s.Session, s.SessionID = st.State, st.SessionID
		if st.Track != nil && (s.Current == nil || s.Current.ID != st.Track.ID) {
			s.Current = &Row{ID: st.Track.ID, Artist: st.Track.Artist, Title: st.Track.Title, Album: st.Track.Album,
				LengthMs: st.Track.LengthMs, CoverURL: st.Track.CoverURL, Started: m.now(), Status: Recording}
		}
		m.trackPause(s)
	})
}

// SetSettings replaces the settings values.
func (m *Model) SetSettings(values map[string]any) {
	m.update(func(s *State) {
		s.Settings = make(map[string]any, len(values))
		for k, v := range values {
			s.Settings[k] = v
		}
	})
}

// SetLogs replaces the log lines (from log.tail).
func (m *Model) SetLogs(lines []proto.LogEvent) {
	m.update(func(s *State) {
		s.Logs = append([]proto.LogEvent(nil), lines...)
		trimLogs(s)
	})
}

func trimLogs(s *State) {
	if len(s.Logs) > maxLogs {
		s.Logs = s.Logs[len(s.Logs)-maxLogs:]
	}
}

// Replay applies a burst of events, such as events.recent on connect.
func (m *Model) Replay(events []proto.Event) {
	m.update(func(s *State) {
		for _, ev := range events {
			if ev.Method != proto.EventLog {
				m.apply(s, ev)
			}
		}
	})
}

// Apply folds one event into the state.
func (m *Model) Apply(ev proto.Event) {
	if ev.Method == proto.EventLevel {
		// Each report replaces the last: decoded over it, one without
		// channels would keep the last one's.
		var level proto.LevelEvent
		_ = ev.Decode(&level)
		m.mu.Lock()
		m.s.Level = level
		levels := append([]func(){}, m.levels...)
		// Audio is back: the warning that none arrived no longer holds.
		cleared := m.s.LastError != nil && m.s.LastError.Code == proto.ErrorCaptureStalled
		if cleared {
			m.s.LastError = nil
		}
		listeners := append([]func(){}, m.listeners...)
		m.mu.Unlock()
		for _, l := range levels {
			l()
		}
		if cleared {
			for _, l := range listeners {
				l()
			}
		}
		m.notify(ev)
		return
	}
	m.update(func(s *State) { m.apply(s, ev) })
	m.notify(ev)
}

// OnEvent registers fn for each live event, after the state took it in.
func (m *Model) OnEvent(fn func(proto.Event)) {
	m.mu.Lock()
	m.events = append(m.events, fn)
	m.mu.Unlock()
}

func (m *Model) notify(ev proto.Event) {
	m.mu.Lock()
	events := append([]func(proto.Event){}, m.events...)
	m.mu.Unlock()
	for _, fn := range events {
		fn(ev)
	}
}

// OnLevel registers fn for level events.
func (m *Model) OnLevel(fn func()) {
	m.mu.Lock()
	m.levels = append(m.levels, fn)
	m.mu.Unlock()
}

// Live is the current track, the session state and the level, without
// copying the rest of the state.
func (m *Model) Live() (current *Row, session proto.SessionState, level proto.LevelEvent) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.s.Current != nil {
		c := *m.s.Current
		current = &c
	}
	return current, m.s.Session, m.s.Level
}

func (m *Model) apply(s *State, ev proto.Event) {
	switch ev.Method {
	case proto.EventSessionState:
		var e proto.SessionStateEvent
		if ev.Decode(&e) != nil {
			return
		}
		if s.Session == proto.StateIdle && e.State != proto.StateIdle {
			// A new session starts a new list, with the last one's takes still
			// on their way to their files.
			var saving []Row
			for _, r := range s.Rows {
				if r.Status == Saving {
					saving = append(saving, r)
				}
			}
			s.Rows, s.Current, s.LastError, s.Playlist, s.EndedAtRecorded = saving, nil, nil, "", false
		}
		s.Session = e.State
		if e.State == proto.StateIdle {
			s.Playlist, s.EndedAtRecorded = e.Playlist, e.AtRecorded
		}
		m.trackPause(s)
		// Waiting means the core follows no item: what was playing ended.
		if e.State == proto.StateIdle || e.State == proto.StateWaiting {
			m.retire(s)
		}
	case proto.EventTrackStarted:
		var e proto.TrackStartedEvent
		if ev.Decode(&e) != nil {
			return
		}
		// A reconnecting client can see a start twice: once replayed, once
		// live.
		if m.cleared[e.ID] || (s.Current != nil && s.Current.ID == e.ID) {
			return
		}
		for _, r := range s.Rows {
			if r.ID == e.ID {
				return
			}
		}
		m.retire(s)
		s.Current = &Row{ID: e.ID, Artist: e.Artist, Title: e.Title, Album: e.Album, LengthMs: e.LengthMs,
			CoverURL: e.CoverURL, Started: m.now(), Status: Recording}
		if e.Source != nil {
			s.Current.source(*e.Source)
		}
		m.trackPause(s)
	case proto.EventCaptureFormat:
		// The track playing is captured in the new format from now on,
		// skipped or not: the card says it, not the format of a take that
		// ended (#1120).
		var e proto.CaptureFormatEvent
		if ev.Decode(&e) == nil && s.Current != nil {
			s.Current.source(e.Source)
		}
	case proto.EventTrackFinished:
		var e proto.TrackFinishedEvent
		if ev.Decode(&e) != nil {
			return
		}
		m.edit(s, e.ID, func(r *Row) {
			r.Status, r.Path, r.DurationMs, r.Bytes, r.TaggedBy = Saved, e.Path, e.DurationMs, e.Bytes, e.TaggedBy
			r.Partial, r.PauseFade, r.LowVolume, r.Muted, r.Keepable = e.Partial, e.PauseFade, e.LowVolume, e.Muted, false
		})
		// The tracks played again while this take was being saved have its
		// file now.
		eachRow(s, func(r *Row) {
			if r.RecordedBy == e.ID && r.Path == "" {
				r.Path = e.Path
			}
		})
	case proto.EventTrackSkipped:
		var e proto.TrackSkippedEvent
		if ev.Decode(&e) != nil {
			return
		}
		path := e.Path
		if e.Of != "" {
			eachRow(s, func(r *Row) {
				if r.ID == e.Of && r.Status == Saved {
					path = r.Path
				}
			})
		}
		m.edit(s, e.ID, func(r *Row) {
			r.Status, r.Reason, r.Path, r.RecordedBy = Skipped, e.Reason, path, e.Of
			recorded(r, e.RecordedMs)
		})
	case proto.EventTrackEncoding:
		var e proto.TrackEncodingEvent
		if ev.Decode(&e) != nil {
			return
		}
		m.edit(s, e.ID, func(r *Row) {
			// Its take ended: the recorder hands it on.
			if r.Status == Recording {
				r.Status = Saving
			}
			if r.Status != Saving {
				return
			}
			eta := -1
			if e.EtaS != nil {
				eta = *e.EtaS
			}
			r.Encoding = Encoding{Phase: e.Phase, Percent: e.Percent, EtaS: eta, StalledS: e.StalledS}
		})
	case proto.EventTrackKeepable:
		var e proto.TrackKeepableEvent
		if ev.Decode(&e) != nil {
			return
		}
		m.edit(s, e.ID, func(r *Row) {
			r.Keepable = e.Keepable && r.Status == Skipped
			if r.Keepable {
				recorded(r, e.RecordedMs)
			}
		})
	case proto.EventLevel:
		s.Level = proto.LevelEvent{}
		_ = ev.Decode(&s.Level)
	case proto.EventTargetState:
		// Whole: an event without output says the output is no longer known.
		var e proto.TargetStateEvent
		if ev.Decode(&e) == nil {
			s.Target = e
			s.TargetKnown = true
			if o := e.Output; o != nil {
				s.LastOutput = o
				if !o.Default {
					s.PlayedTo = o.Name
				}
			}
			// core.info checked once, on connect; keep its answer current.
			for i := range s.Info.Checks {
				if c := &s.Info.Checks[i]; c.ID == proto.CheckPlayerRunning {
					c.OK, c.Args = s.Target.Running, nil
					if s.Target.Running {
						c.Args = []string{strconv.Itoa(s.Target.PID)}
					}
					c.Detail = CheckDetail(*c, "")
				}
			}
		}
	case proto.EventSettingsChanged:
		var e proto.SettingsValues
		if ev.Decode(&e) == nil {
			for k, v := range e.Values {
				s.Settings[k] = v
			}
		}
	case proto.EventLog:
		var e proto.LogEvent
		if ev.Decode(&e) == nil {
			s.Logs = append(s.Logs, e)
			trimLogs(s)
		}
	case proto.EventError:
		var e proto.ErrorEvent
		if ev.Decode(&e) != nil {
			return
		}
		// A report for the bug tracker only is no warning.
		if e.Code == proto.ErrorNoTimeline {
			return
		}
		// No message withdraws the warning of that code, and no other.
		if e.Msg == "" {
			if s.LastError != nil && s.LastError.Code == e.Code {
				s.LastError = nil
			}
			return
		}
		s.LastError = &e
	}
}

// retire moves the current track into the list: it is being finished
// unless an event already said how it ended.
func (m *Model) retire(s *State) {
	if s.Current == nil {
		return
	}
	r := *s.Current
	if r.Status == Recording {
		r.Status = Saving
	}
	s.Rows = append([]Row{r}, s.Rows...)
	s.Current = nil
}

// edit changes the row with id, current or listed. A skip of the current
// track (an advert, a duplicate) keeps it current: it is still playing.
// eachRow calls fn with each row of the list and the current track's.
func eachRow(s *State, fn func(*Row)) {
	if s.Current != nil {
		fn(s.Current)
	}
	for i := range s.Rows {
		fn(&s.Rows[i])
	}
}

func (m *Model) edit(s *State, id string, fn func(*Row)) {
	if s.Current != nil && s.Current.ID == id {
		fn(s.Current)
		if s.Current.Status != Skipped {
			m.retire(s)
		}
		return
	}
	for i := range s.Rows {
		if s.Rows[i].ID == id {
			fn(&s.Rows[i])
			return
		}
	}
}

// recorded sets how long a skipped take recorded, when the recorder says:
// one older than recorded_ms does not, and the row keeps its track's
// length.
func recorded(r *Row, ms int64) {
	if ms > 0 {
		r.DurationMs = ms
	}
}

// trackPause times the current track's pauses as the session enters and
// leaves Paused.
func (m *Model) trackPause(s *State) {
	c := s.Current
	if c == nil {
		return
	}
	paused := s.Session == proto.StatePaused
	switch {
	case paused && c.PausedAt.IsZero():
		c.PausedAt = m.now()
	case !paused && !c.PausedAt.IsZero():
		c.PausedFor += m.now().Sub(c.PausedAt)
		c.PausedAt = time.Time{}
	}
}

// Elapsed is how long the current track has been recording, without its
// pauses: the core cuts them out of the take.
func (m *Model) Elapsed(r Row) time.Duration {
	if r.Started.IsZero() {
		return 0
	}
	end := m.now()
	if !r.PausedAt.IsZero() {
		end = r.PausedAt
	}
	d := end.Sub(r.Started) - r.PausedFor
	if r.LengthMs > 0 && d > time.Duration(r.LengthMs)*time.Millisecond {
		return time.Duration(r.LengthMs) * time.Millisecond
	}
	return d
}

// SortRows orders a copy of rows for the library: "date", "artist" or "title".
func SortRows(rows []Row, by string) []Row {
	out := append([]Row(nil), rows...)
	sort.SliceStable(out, func(i, j int) bool {
		switch by {
		case "artist":
			if out[i].Artist != out[j].Artist {
				return out[i].Artist < out[j].Artist
			}
			return out[i].Title < out[j].Title
		case "title":
			return out[i].Title < out[j].Title
		}
		return out[i].Started.After(out[j].Started)
	})
	return out
}
