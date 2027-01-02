// Package proto is the messaging contract between the spytify core daemon and
// its clients. Actions are JSON-RPC 2.0 requests sent by a client; events are
// JSON-RPC notifications the core broadcasts to every connected client. The
// wire framing is one JSON object per line.
package proto

//go:generate go run ../../internal/tools/genschema -o schema.json

import "encoding/json"

// Protocol is bumped whenever a method, event or payload changes shape.
const Protocol = 1

// Version is the core version, overridden at build time with
// -ldflags "-X github.com/spytify/spytify/pkg/proto.Version=v2.0.0-alpha.1"
// (scripts/version.sh). Without it, a build is a development one.
var Version = "v0.0.0-dev"

// Actions (client to core).
const (
	MethodCoreInfo      = "core.info"
	MethodCoreShutdown  = "core.shutdown"
	MethodSessionStart  = "session.start"
	MethodSessionStop   = "session.stop"
	MethodSessionStatus = "session.status"
	MethodSettingsGet   = "settings.get"
	MethodSettingsSet   = "settings.set"
	MethodSettingsReset = "settings.reset"
	MethodPlayerControl = "player.control"
	MethodPlayerLaunch  = "player.launch"
	MethodLogTail       = "log.tail"
	MethodEventsRecent  = "events.recent"
	MethodTrackKeep     = "track.keep"
	// MethodTrackStopEncode stops a take on its way to its file, which is
	// then not saved.
	MethodTrackStopEncode = "track.stop_encode"
)

// Events (core to clients).
const (
	EventSessionState    = "session.state"
	EventTrackStarted    = "track.started"
	EventTrackFinished   = "track.finished"
	EventTrackSkipped    = "track.skipped"
	EventTrackKeepable   = "track.keepable"
	EventTrackEncoding   = "track.encoding"
	EventLevel           = "level"
	EventSettingsChanged = "settings.changed"
	EventTargetState     = "target.state"
	EventCaptureFormat   = "capture.format"
	EventLog             = "log"
	EventError           = "error"
)

// SessionState is the state of the recording session.
type SessionState string

const (
	StateIdle      SessionState = "idle"
	StateWaiting   SessionState = "waiting"
	StateRecording SessionState = "recording"
	StateAd        SessionState = "ad"
	StatePaused    SessionState = "paused"
	StateStopping  SessionState = "stopping"
)

// SkipReason says why a track was not saved.
type SkipReason string

const (
	SkipDuplicate  SkipReason = "duplicate"
	SkipTooShort   SkipReason = "too_short"
	SkipAd         SkipReason = "ad"
	SkipIncomplete SkipReason = "incomplete"
	// SkipSeeked is a track whose position jumped while it played: the
	// audio no longer matches the published track, whatever its length.
	SkipSeeked SkipReason = "seeked"
	// SkipLowQuality is a track recorded in a format too poor for music,
	// under 44.1 kHz or in mono, as from a Bluetooth headset in a call. It
	// can still be saved with track.keep.
	SkipLowQuality SkipReason = "low_quality"
	// SkipSilent is a track whose take held only silence, as when the
	// player is muted in its own volume: there is nothing to keep.
	SkipSilent SkipReason = "silent"
	// SkipEncodeStopped is a take whose way to its file was stopped,
	// waiting or under way, with track.stop_encode or core.shutdown's
	// stop_encodes: its file is not made, and its audio is not kept.
	SkipEncodeStopped SkipReason = "encode_stopped"
	// SkipLatePause is a take paused with the pause told more than a
	// second after its sound stopped, as some media sessions tell it on
	// Windows: the silence before that second stays in the take, which is
	// not saved. It can still be saved with track.keep.
	SkipLatePause SkipReason = "late_pause"
)

// PlayerCmd is a player transport command, for player.control.
type PlayerCmd string

const (
	CmdPlay     PlayerCmd = "play"
	CmdPause    PlayerCmd = "pause"
	CmdNext     PlayerCmd = "next"
	CmdPrevious PlayerCmd = "previous"
	// CmdRestart plays the current track again from its beginning, so a
	// session started in the middle of it can record it whole.
	CmdRestart PlayerCmd = "restart"
	// CmdFullVolume sets the player's own volume to 100%, where a session
	// records it.
	CmdFullVolume PlayerCmd = "full_volume"
)

// TargetInfo is the resolved SPYTIFY_TARGET_* configuration.
type TargetInfo struct {
	Process  string `json:"process"`
	MPRIS    string `json:"mpris,omitempty"`
	BundleID string `json:"bundle_id,omitempty"`
	Launch   string `json:"launch,omitempty"`
}

// Check is one line of the capability probe shown before Record is enabled.
// An Advice check that fails only lowers quality: recording still works.
//
// The window words a check from its ID and Args, the facts its words take;
// a Detail that holds only a fact, as a path or an error, it shows as it
// comes. Name and Detail say it all in English, for the bug tracker and for
// a window older than the IDs.
type Check struct {
	ID     CheckID  `json:"id,omitempty"`
	Name   string   `json:"name"`
	OK     bool     `json:"ok"`
	Detail string   `json:"detail,omitempty"`
	Args   []string `json:"args,omitempty"`
	Advice bool     `json:"advice,omitempty"`
	// Facts say what the check found, without a name or a path, for the
	// bug tracker: where the output folder is, say.
	Facts map[string]string `json:"facts,omitempty"`
}

// CheckID names a check. The comment of each says what its Args hold, or
// what its Detail is when it has none.
type CheckID string

const (
	// CheckTarget is the player configured: its process names.
	CheckTarget CheckID = "target"
	// CheckPlayerRunning is the player running: its pid when it runs.
	CheckPlayerRunning CheckID = "player_running"
	// CheckFFmpeg is ffmpeg found; Detail: its version, or why not. Args:
	// "blocked" when Windows' application control refused to run it.
	CheckFFmpeg CheckID = "ffmpeg"
	// CheckEncoder is ffmpeg having encode.format's encoder: the encoder,
	// then the format, then, when ffmpeg did not run to list its encoders,
	// "not_run", or "blocked" when Windows' application control refused
	// it; Detail then says why.
	CheckEncoder CheckID = "encoder"
	// CheckPlayerHeard is the capture not hearing only silence while the
	// player played: the player muted in its own volume or in the system's
	// mixer, or, on macOS, a refused System Audio Recording permission.
	CheckPlayerHeard CheckID = "player_heard"
	// CheckOutputWritable is the output folder written to; Detail: the
	// folder, or why not. Without it, no recording starts (CodeOutputDir).
	// Args: "denied" when the system refused the write, access denied.
	CheckOutputWritable CheckID = "output_writable"
	// CheckMacOS is macOS 14.2 or later: the version.
	CheckMacOS CheckID = "macos"
	// CheckWindows is Windows 10 2004 or later: the build.
	CheckWindows CheckID = "windows"
	// CheckHelper is Windows' capture helper found: its path; Detail: why
	// not. Args: "missing" when it is neither next to spytifyd nor on PATH.
	CheckHelper CheckID = "capture_helper"
	// CheckTapHelper is macOS' capture helper found: its path; Detail: why
	// not.
	CheckTapHelper CheckID = "tap_helper"
	// CheckAppleScript is osascript found; Detail: why not.
	CheckAppleScript CheckID = "applescript"
	// CheckMediaSessions is Windows' media session API answering, which
	// tells what plays; Detail: why not. Args: "no_session" when the player
	// runs with no media session of its own, or NoAppID when one of the
	// sessions there are has no app id, then DefaultPlayer or
	// "other_player", then the sessions there are.
	CheckMediaSessions CheckID = "media_sessions"
	// CheckCapture is a Linux capture found: pipewire or pulseaudio.
	CheckCapture CheckID = "capture"
	// CheckNoCapture is a system with no capture: the system.
	CheckNoCapture CheckID = "no_capture"
	// CheckSessionBus is the D-Bus session bus reached; Detail: why not.
	CheckSessionBus CheckID = "session_bus"
	// CheckSampleRates is PipeWire allowing 44.1 kHz, an advice: the
	// allowed rates, none when they are not known.
	CheckSampleRates CheckID = "sample_rates"
	// CheckFakePlayer is spytifyd --fake's player; Detail: its timeline.
	CheckFakePlayer CheckID = "fake_player"
)

type CoreInfoResult struct {
	Version  string     `json:"version"`
	Protocol int        `json:"protocol"`
	Target   TargetInfo `json:"target"`
	Platform string     `json:"platform"`
	Checks   []Check    `json:"checks"`
	Warnings []string   `json:"warnings,omitempty"`
}

type CoreShutdownParams struct {
	// StopEncodes stops the takes still on their way to their files, which
	// are not saved (track.skipped, encode_stopped). Without it, the
	// recorder exits once they are saved.
	StopEncodes bool `json:"stop_encodes,omitempty"`
}

type SessionStartParams struct {
	SingleTrack *bool `json:"single_track,omitempty"`
}

type SessionStartResult struct {
	SessionID string `json:"session_id"`
}

type SessionStopParams struct {
	// Now ends the current track where it is instead of letting it finish;
	// it is not saved, unless with track.keep.
	Now bool `json:"now,omitempty"`
}

type SessionStopResult struct {
	Recorded int  `json:"recorded"`
	Skipped  int  `json:"skipped"`
	Stopping bool `json:"stopping,omitempty"`
}

type Counters struct {
	Recorded int   `json:"recorded"`
	Skipped  int   `json:"skipped"`
	Ads      int   `json:"ads"`
	Bytes    int64 `json:"bytes"`
	Overruns int64 `json:"overruns"`
}

// Track is the metadata of a track as the session sees it.
type Track struct {
	ID       string `json:"id"`
	Artist   string `json:"artist"`
	Title    string `json:"title"`
	Album    string `json:"album,omitempty"`
	LengthMs int64  `json:"length_ms"`
	CoverURL string `json:"cover_url,omitempty"`
}

type SessionStatusResult struct {
	State     SessionState `json:"state"`
	SessionID string       `json:"session_id,omitempty"`
	Track     *Track       `json:"track,omitempty"`
	Counters  Counters     `json:"counters"`
}

type SettingsGetParams struct {
	Keys []string `json:"keys,omitempty"`
}

type SettingsValues struct {
	Values map[string]any `json:"values"`
}

type SettingsSetParams struct {
	Values map[string]any `json:"values"`
}

type SettingsSetResult struct {
	Applied  []string          `json:"applied"`
	Rejected map[string]string `json:"rejected"`
}

type SettingsResetParams struct {
	// Prefix limits the reset to keys under it, such as "output" or "recorder".
	Prefix string `json:"prefix,omitempty"`
}

type PlayerControlParams struct {
	Cmd PlayerCmd `json:"cmd"`
}

type LogTailParams struct {
	Lines int `json:"lines"`
}

type LogTailResult struct {
	Lines []LogEvent `json:"lines"`
}

type EventsRecentResult struct {
	Events []Event `json:"events"`
}

type Empty struct{}

// Event payloads.

type SessionStateEvent struct {
	State SessionState `json:"state"`
	// Playlist is, as the session ends, the .m3u8 written for it
	// (output.playlist), or the one its tracks still being saved go to.
	Playlist string `json:"playlist,omitempty"`
	// AtRecorded is, as the session ends, that it ended at a track already
	// recorded (recorder.stop_at_recorded).
	AtRecorded bool `json:"at_recorded,omitempty"`
}

type TrackStartedEvent struct {
	Track
	// Source is the audio as the player delivers it.
	Source *AudioSource `json:"source,omitempty"`
	// Cut is how the recorder found where the track starts.
	Cut *TrackCut `json:"cut,omitempty"`
}

// TrackCut is how the recorder placed a track's start.
type TrackCut struct {
	// Kind is first (the session's first track), boundary (the track
	// before ended) or interrupt (it was cut short).
	Kind string `json:"kind"`
	// By is what placed the cut: silence, dip (two tracks faded into each
	// other), edge (a skip, mid-note), length (gapless, from the track
	// before's declared length) or notice (where the player said the track
	// changed, nothing better found); for a first track, first_sound or
	// notice.
	By string `json:"by"`
	// OffsetMs is how far the cut is from where the player said the track
	// changed: negative before it.
	OffsetMs int64 `json:"offset_ms"`
}

// AudioSource is the captured stream's format.
type AudioSource struct {
	SampleRate int `json:"sample_rate"`
	Channels   int `json:"channels"`
	// Bits is the size of a sample, as the take's temp WAV holds it.
	Bits int `json:"bits,omitempty"`
}

// CaptureFormatEvent says the capture's stream was made again in another
// format, in Source: the player moved to another output, a call took the
// headset, or the first audio came in another format than the one
// guessed. The track playing is captured in it from now on, whether its
// take goes on or ended there.
type CaptureFormatEvent struct {
	Source AudioSource `json:"source"`
}

type TrackFinishedEvent struct {
	ID string `json:"id"`
	// Counter is the number this file got with output.prefix counter, in
	// its name; the next file gets one more (output.counter_next).
	Counter    int64  `json:"counter,omitempty"`
	Path       string `json:"path"`
	DurationMs int64  `json:"duration_ms"`
	Bytes      int64  `json:"bytes"`
	Tagged     bool   `json:"tagged"`
	TaggedBy   string `json:"tagged_by,omitempty"`
	// Timings is how long saving the file took, step by step.
	Timings *FinishTimings `json:"timings,omitempty"`
	// Partial is a take saved with track.keep: only the part that played,
	// or all of one recorded in low quality.
	Partial bool `json:"partial,omitempty"`
	// PauseFade is a take paused mid-track whose player faded out before
	// the pause and in after it: the pause is cut out, but the two fades
	// meet where it was, a dip that is heard. Its name ends in
	// " (pause fade)".
	PauseFade bool `json:"pause_fade,omitempty"`
	// LowVolume is a take recorded while the player's own volume was under
	// 100%: it is quieter than the track. Its name ends in " (low volume)".
	LowVolume bool `json:"low_volume,omitempty"`
	// Muted is a take the player went digitally silent in, mid-track, as
	// when muted in its own volume: a gap is heard. Its name ends in
	// " (muted)".
	Muted bool `json:"muted,omitempty"`
}

// FinishTimings are the steps between the end of a track and its file.
type FinishTimings struct {
	Format   string `json:"format"`
	TrimMs   int64  `json:"trim_ms"`
	CoverMs  int64  `json:"cover_ms"`
	EncodeMs int64  `json:"encode_ms"`
	TagMs    int64  `json:"tag_ms"`
	TotalMs  int64  `json:"total_ms"`
}

type TrackSkippedEvent struct {
	ID     string     `json:"id"`
	Reason SkipReason `json:"reason"`
	// Path is the file a track skipped as already recorded has. While
	// that file is being saved by a take of this session, Of is that
	// take's ID instead, and its track.finished names the file.
	Path string `json:"path,omitempty"`
	Of   string `json:"of,omitempty"`
	// RecordedMs is how long the take recorded, when the recorder skipped
	// it once it read all of it: as long as its file plays once kept with
	// track.keep. It is absent for a track that recorded nothing, such as
	// an ad or a track already recorded, for a take stopped before it was
	// read, and for a take skipped as it played, such as by a seek or
	// Stop: its track.keepable says it then.
	RecordedMs int64 `json:"recorded_ms,omitempty"`
}

// TrackKeepableEvent says whether a skipped take can still be saved with
// track.keep. The last takes cut short, stopped, moved along their track
// bar or recorded in low quality can, as many as recorder.keepable_takes
// says and the output folder's disk has room for: the oldest take's audio
// is let go once one more is held, or once the disk has less free than the
// recording needs.
type TrackKeepableEvent struct {
	ID       string `json:"id"`
	Keepable bool   `json:"keepable"`
	// RecordedMs is how long the take recorded, with Keepable: as long as
	// the file track.keep saves plays.
	RecordedMs int64 `json:"recorded_ms,omitempty"`
}

// EncodePhase is where a take is on its way to its file.
type EncodePhase string

const (
	// PhaseWaiting is a take behind another: ffmpeg runs on one at a time.
	PhaseWaiting EncodePhase = "waiting"
	// PhaseLoudness is recorder.normalize's pass, which measures the take.
	PhaseLoudness EncodePhase = "loudness"
	// PhaseEncode is the pass that writes the file.
	PhaseEncode EncodePhase = "encode"
)

// EncodeStallS is how long ffmpeg may go without moving through a take,
// in seconds, before the recorder stops it and the take fails (error,
// encode). A run that moves has no limit.
const EncodeStallS = 60

// TrackEncodingEvent is a take on its way to its file, during the session
// or after it: once as it waits behind another, then about twice a second
// while ffmpeg runs a pass on it. track.finished or track.skipped ends it.
type TrackEncodingEvent struct {
	ID    string      `json:"id"`
	Phase EncodePhase `json:"phase"`
	// Percent is how much of the take's audio the pass went through, from
	// 0 to 100.
	Percent int `json:"percent"`
	// EtaS is how many seconds the pass still needs at the speed it went so
	// far; absent until that speed is known.
	EtaS *int `json:"eta_s,omitempty"`
	// StalledS is how long ffmpeg has not moved through the audio, in whole
	// seconds: 0 while it moves. It is stopped at EncodeStallS.
	StalledS int `json:"stalled_s"`
}

type TrackStopEncodeParams struct {
	// ID is the take, as track.started named it.
	ID string `json:"id"`
}

type TrackKeepParams struct {
	// ID is the take to save, from track.keepable; empty saves the one
	// there is.
	ID string `json:"id,omitempty"`
}

// LevelEvent is the level since the last one: over every channel, then
// each channel's in the stream's order, left then right for stereo.
type LevelEvent struct {
	PeakDBFS float64        `json:"peak_dbfs"`
	RMSDBFS  float64        `json:"rms_dbfs"`
	Channels []ChannelLevel `json:"channels,omitempty"`
}

type ChannelLevel struct {
	PeakDBFS float64 `json:"peak_dbfs"`
	RMSDBFS  float64 `json:"rms_dbfs"`
}

type TargetStateEvent struct {
	Running bool `json:"running"`
	PID     int  `json:"pid,omitempty"`
	// Output is the output device the player plays to, while a session
	// records and the capture knows it: on Windows and macOS.
	Output *PlayerOutput `json:"output,omitempty"`
}

// PlayerOutput is the output device the player plays to, as the capture
// helper found it. Its name is the user's: it is shown, never reported.
type PlayerOutput struct {
	Name string `json:"name"`
	// Rate is the device's mix rate, in Hz.
	Rate int `json:"rate"`
	// Default is set when the player had no audio session yet: the output
	// is the system's default one, where it most likely plays.
	Default bool `json:"default,omitempty"`
	// Kind is what the output is, on Windows: speakers, line, headphones,
	// headset, handset, microphone, digital, spdif, display (HDMI or
	// DisplayPort), network or unknown. On macOS, only display, for an
	// HDMI or DisplayPort output.
	Kind string `json:"kind,omitempty"`
	// Bus is how the output's device is connected. On Windows: bluetooth,
	// usb, or the name of the bus Windows gives, in lower case, such as
	// hdaudio (a sound card or a graphics card's HDMI), root or swd (a
	// virtual device such as VB-Cable). On macOS, its transport type:
	// bluetooth, usb, hdmi, displayport, airplay, builtin, virtual (such as
	// VB-Cable), aggregate or thunderbolt.
	Bus string `json:"bus,omitempty"`
	// Channels is, on Windows, how many channels the output mixes, 0 when
	// not known. What the player plays to an output of one is recorded in
	// mono, and a sound on one side of the stereo can be lost: from an
	// output whose format names no speaker, Windows keeps the left channel
	// alone.
	Channels int `json:"channels,omitempty"`
	// Endpoint is, on Windows, the output's endpoint id, as Core Audio
	// gives it: {0.0.0.00000000}.{…}. The window opens the output's page
	// in Windows' Sound settings with it. "" when not known.
	Endpoint string `json:"endpoint,omitempty"`
}

// Some of PlayerOutput's kinds and buses.
const (
	OutputKindSpeakers   = "speakers"
	OutputKindHeadphones = "headphones"
	OutputKindHeadset    = "headset"
	OutputKindDisplay    = "display"
	OutputBusBluetooth   = "bluetooth"
	OutputBusUSB         = "usb"
	OutputBusRoot        = "root"
	OutputBusSoftware    = "swd"
	OutputBusHDMI        = "hdmi"
	OutputBusDisplayPort = "displayport"
	OutputBusAirPlay     = "airplay"
)

// LogLevel is a log line's level.
type LogLevel string

const (
	LogError LogLevel = "error"
	LogInfo  LogLevel = "info"
	LogDebug LogLevel = "debug"
)

type LogEvent struct {
	Level LogLevel `json:"level"`
	Msg   string   `json:"msg"`
	TS    string   `json:"ts"`
}

// ErrorCode names a failure or a warning.
type ErrorCode string

const (
	// ErrorOutputDir is an output folder that cannot be written to, or
	// that went away during a session, which stops it.
	ErrorOutputDir    ErrorCode = "output_dir"
	ErrorDiskFull     ErrorCode = "disk_full"
	ErrorTempFile     ErrorCode = "temp_file"
	ErrorWrite        ErrorCode = "write"
	ErrorRingOverflow ErrorCode = "ring_overflow"
	// ErrorCaptureStalled is no audio from the capture while the player
	// plays.
	ErrorCaptureStalled ErrorCode = "capture_stalled"
	// ErrorCaptureSilent is only silence from the capture while the
	// player plays. Sent again with no Msg, it withdraws the warning, as
	// ErrorCaptureLowQuality does.
	ErrorCaptureSilent     ErrorCode = "capture_silent"
	ErrorCaptureLowQuality ErrorCode = "capture_low_quality"
	// ErrorPlayerVolumeLow is the player's own volume under 100% during a
	// session, in Volume. Sent again with no Msg, it withdraws the warning.
	ErrorPlayerVolumeLow ErrorCode = "player_volume_low"
	// A track's file failed on its way to the output folder.
	ErrorRead        ErrorCode = "read"
	ErrorEncode      ErrorCode = "encode"
	ErrorRename      ErrorCode = "rename"
	ErrorCounterFull ErrorCode = "counter_full"
	// ErrorNoTimeline is the player's media session answering with no
	// timeline, on Windows, in Facts: for the bug tracker only, the window
	// shows nothing of it (#933).
	ErrorNoTimeline ErrorCode = "no_timeline"
	// ErrorNoMediaSession is the player running with no media session on
	// Windows: it tells nothing of what it plays, so no track is recorded;
	// Facts name the sessions there are. Sent again with no Msg, it
	// withdraws the warning (#960).
	ErrorNoMediaSession ErrorCode = "no_media_session"
)

// ErrorEvent is a failure or a warning, by its code. Msg is what the
// recorder found, in English, for the log and the bug tracker; the window
// words its known codes itself, from the code and the facts that follow.
type ErrorEvent struct {
	Code  ErrorCode `json:"code"`
	Msg   string    `json:"msg"`
	Fatal bool      `json:"fatal"`
	// Source is the capture's format, for capture_low_quality.
	Source *AudioSource `json:"source,omitempty"`
	// FreeMB is the space left in the output folder, in millions of bytes,
	// for disk_full.
	FreeMB *int64 `json:"free_mb,omitempty"`
	// Volume is the player's own volume in percent, for player_volume_low.
	Volume *int `json:"volume,omitempty"`
	// Denied is a write to the output folder the system refused, access
	// denied, on any OS; on Windows, ransomware protection may hold the
	// folder.
	Denied bool `json:"denied,omitempty"`
	// Facts say what the recorder knew when it happened, without a name or
	// a path, for the bug tracker.
	Facts map[string]string `json:"facts,omitempty"`
	// DefaultPlayer is, for no_media_session, the player the build records
	// by default, whose own setting the window can name.
	DefaultPlayer bool `json:"default_player,omitempty"`
	// NoAppID is, for no_media_session, Windows listing a media session
	// with no app id, which cannot be told to be the player's (#965).
	NoAppID bool `json:"no_app_id,omitempty"`
}

// Event is a decoded notification: its method name and raw payload.
type Event struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// Decode unmarshals the payload into v.
func (e Event) Decode(v any) error {
	return json.Unmarshal(e.Params, v)
}
