package proto

// MethodSpec describes one action for documentation and the JSON schema.
type MethodSpec struct {
	Name   string
	Params any
	Result any
	Doc    string
}

// EventSpec describes one event.
type EventSpec struct {
	Name    string
	Payload any
	Doc     string
}

// Methods is every action the core answers.
var Methods = []MethodSpec{
	{MethodCoreInfo, nil, CoreInfoResult{}, "versions, resolved target and capability checks; first call on connect"},
	{MethodSessionStart, SessionStartParams{}, SessionStartResult{}, "fails when a recording cannot start: the error says why, and core.info's checks (Logs > Diagnostics in the app) what to fix"},
	{MethodSessionStop, SessionStopParams{}, SessionStopResult{}, "lets the current track finish, unless now; a track ended by now can be saved with track.keep"},
	{MethodSessionStatus, nil, SessionStatusResult{}, "snapshot for late-joining clients"},
	{MethodSettingsGet, SettingsGetParams{}, SettingsValues{}, "every setting when keys is empty"},
	{MethodSettingsSet, SettingsSetParams{}, SettingsSetResult{}, "validated, persisted, then settings.changed fires"},
	{MethodSettingsReset, SettingsResetParams{}, Empty{}, "back to defaults, all keys or those under a prefix"},
	{MethodPlayerControl, PlayerControlParams{}, Empty{}, "play, pause, next, previous, restart (from 0:00) or full_volume (the player's own volume to 100%) through the player's local interface"},
	{MethodPlayerLaunch, nil, Empty{}, "opens the player if it is not running: SPYTIFY_TARGET_LAUNCH, else the OS's way"},
	{MethodLogTail, LogTailParams{}, LogTailResult{}, "last N log lines"},
	{MethodEventsRecent, nil, EventsRecentResult{}, "the last 200 events but level, log and track.encoding, then the last track.encoding of each take still on its way to its file, for a client that connects mid-session (log lines come from log.tail)"},
	{MethodTrackKeep, TrackKeepParams{}, Empty{}, "saves a keepable take after all, as \"<title> (partial)\", or \"<title> (low quality)\" for one skipped as low_quality; fails once it is no longer keepable"},
	{MethodTrackStopEncode, TrackStopEncodeParams{}, Empty{}, "stops a take on its way to its file, waiting or under way: it is not saved (track.skipped, encode_stopped); fails once it is no longer on its way"},
	{MethodCoreShutdown, CoreShutdownParams{}, Empty{}, "stops the session, then exits once the takes still on their way to their files are saved; with stop_encodes, at once, and those takes are not saved"},
}

// Events is every notification the core broadcasts.
var Events = []EventSpec{
	{EventSessionState, SessionStateEvent{}, "every transition"},
	{EventTrackStarted, TrackStartedEvent{}, "boundary committed"},
	{EventTrackFinished, TrackFinishedEvent{}, "file closed and tagged"},
	{EventTrackSkipped, TrackSkippedEvent{}, "decision made: duplicate, too_short, ad, incomplete, seeked, low_quality, silent, encode_stopped, late_pause"},
	{EventTrackKeepable, TrackKeepableEvent{}, "a take cut short, stopped, moved along its track bar, paused with the pause told late or recorded in low quality can be saved with track.keep, or no longer"},
	{EventTrackEncoding, TrackEncodingEvent{}, "a take on its way to its file, during the session or after it: once as it waits behind another (phase waiting), then twice a second while ffmpeg runs a pass on it (loudness, then encode), with the percent of the take done, eta_s once the speed is known, and stalled_s while ffmpeg does not move, which stops it at 60; events.recent ends with the last one of each take still on its way"},
	{EventLevel, LevelEvent{}, "10 Hz while recording"},
	{EventSettingsChanged, SettingsValues{}, "after any successful settings.set or settings.reset"},
	{EventTargetState, TargetStateEvent{}, "player process appears or exits, or the output device it plays to, in output, changes or is no longer known: output is known while a session records, on Windows and macOS"},
	{EventCaptureFormat, CaptureFormatEvent{}, "the capture is in another format from now on, in source: its stream was made again, or its first audio came in another format than the one guessed. The track playing, which track.started announced in the format before, is captured in it, whether its take goes on or ended there"},
	{EventLog, LogEvent{}, "each log line, every level"},
	{EventError, ErrorEvent{}, "capture, encoder or disk failure, or a warning such as capture_low_quality; one without msg withdraws the warning of its code. msg says what the recorder found, in English; capture_low_quality carries the capture's format in source, disk_full the megabytes left in free_mb, player_volume_low the player's volume in percent in volume"},
}
