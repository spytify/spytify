package ui

import (
	"fmt"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"fyne.io/fyne/v2"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// notices is what the notifications keep from one event to the next, on
// the toolkit's goroutine.
type notices struct {
	// hidden says the window is hidden in the tray: only then do
	// notifications come, the window saying it all otherwise.
	hidden bool
	// stopAsked says the app bar or the tray asked the session to stop.
	stopAsked bool
	// stopped is why the recorder is ending the session on its own.
	stopped string
	// ended is a session that ended on its own, told once its takes still
	// on their way to their files are saved, or skipped.
	ended bool
}

// app.notifications' values, each telling what the one before it does and
// more.
const (
	noticeOff = iota
	noticeProblems
	noticeTracks
)

// stopCodes are the recorder's errors after which it ends the session on
// its own: the disk is full, the output folder is gone, or the counter is
// past its last number.
var stopCodes = map[proto.ErrorCode]bool{proto.ErrorDiskFull: true, proto.ErrorOutputDir: true, proto.ErrorCounterFull: true}

// warnTitles title the problems that leave a session running with nothing
// worth keeping: tracks that sound like a phone call, no audio at all, or
// a player that tells nothing of what it plays.
var warnTitles = map[proto.ErrorCode]string{
	proto.ErrorCaptureLowQuality: lang.RecordingLowQuality,
	proto.ErrorCaptureStalled:    lang.NothingRecorded,
	proto.ErrorCaptureSilent:     lang.NothingRecorded,
	proto.ErrorNoMediaSession:    lang.NothingRecorded,
}

// notify tells, while the window is hidden in the tray, what would
// otherwise wait for it to open (app.notifications): a session that ended
// with no Stop pressed, one recording nothing worth keeping, and with
// "tracks", each saved track. Skips, ads and the player's comings and
// goings are routine. It runs on the link's goroutine.
func (a *App) notify(ev proto.Event) {
	switch ev.Method {
	case proto.EventSessionState:
		// The recorder says idle only once a session ended; any other state
		// is a session, the next one once it did.
		var e proto.SessionStateEvent
		switch {
		case ev.Decode(&e) != nil:
		case e.State == proto.StateIdle:
			fyne.Do(a.sessionEnded)
		default:
			fyne.Do(func() { a.notes.ended = false })
		}
	case proto.EventTrackFinished:
		var e proto.TrackFinishedEvent
		if ev.Decode(&e) == nil {
			fyne.Do(func() {
				a.trackSaved(e)
				a.endedOnceSaved()
			})
		}
	case proto.EventTrackSkipped:
		fyne.Do(a.endedOnceSaved)
	case proto.EventError:
		// No message withdraws a warning: nothing to tell.
		var e proto.ErrorEvent
		if ev.Decode(&e) == nil && e.Msg != "" && (stopCodes[e.Code] || warnTitles[e.Code] != "") {
			fyne.Do(func() { a.recorderError(e) })
		}
	}
}

// sessionEnded tells of a session that ended with no Stop pressed in the
// app: on the recorder's error, or on its own as set (the session timer,
// a single track), or from spytify-cli.
func (a *App) sessionEnded() {
	asked, why := a.notes.stopAsked, a.notes.stopped
	a.notes.stopAsked, a.notes.stopped = false, ""
	if asked {
		return
	}
	if why != "" {
		if _, ok := a.noticeState(noticeProblems); ok {
			a.toast(lang.RecordingStopped, why)
		}
		return
	}
	// The session ends with its capture: its counts wait for its last
	// takes, still on their way to their files.
	a.notes.ended = true
	a.endedOnceSaved()
}

// endedOnceSaved tells of a session that ended on its own, with its counts,
// once none of its takes is on its way to its file any more.
func (a *App) endedOnceSaved() {
	if !a.notes.ended {
		return
	}
	for _, r := range a.m.Snapshot().Rows {
		if r.Status == model.Saving {
			return
		}
	}
	a.notes.ended = false
	s, ok := a.noticeState(noticeProblems)
	if !ok {
		return
	}
	t := s.Totals()
	a.toast(lang.RecordingStopped, fmt.Sprintf(lang.SavedSkipped, t.Saved, t.Skipped))
}

// recorderError keeps why the recorder is ending the session, told once it
// ended, and tells at once of a session recording nothing worth keeping.
func (a *App) recorderError(e proto.ErrorEvent) {
	msg := sentence(model.WarningText(e, runtime.GOOS))
	if stopCodes[e.Code] {
		a.notes.stopped = msg
		return
	}
	s, ok := a.noticeState(noticeProblems)
	if !ok {
		return
	}
	if e.Code == proto.ErrorCaptureSilent {
		// Why, and what to do, wait in the diagnostics.
		msg = fmt.Sprintf(lang.OnlySilenceHeard, playerName(s.Info))
	}
	a.toast(warnTitles[e.Code], msg)
}

// trackSaved tells of each saved track, by its title and artist.
func (a *App) trackSaved(e proto.TrackFinishedEvent) {
	s, ok := a.noticeState(noticeTracks)
	if !ok {
		return
	}
	name := strings.TrimSuffix(filepath.Base(e.Path), filepath.Ext(e.Path))
	for _, r := range s.Rows {
		if r.ID == e.ID && r.Title != "" {
			name = r.Title
			if r.Artist != "" {
				name += lang.Separator + r.Artist
			}
		}
	}
	a.toast(lang.TrackSaved, name)
}

// noticeState is the model's state when a notification of level is due:
// the window is hidden in the tray and app.notifications asks for it.
func (a *App) noticeState(level int) (model.State, bool) {
	if !a.notes.hidden {
		return model.State{}, false
	}
	s := a.m.Snapshot()
	return s, noticeLevel(s.Settings) >= level
}

// noticeLevel is app.notifications as a level. A recorder of an earlier
// build does not have the setting: its default holds.
func noticeLevel(values map[string]any) int {
	mode, _ := values[settings.AppNotifications.String()].(string)
	if mode == "" {
		mode = string(settings.Defaults().Notifications())
	}
	switch settings.Notifications(mode) {
	case settings.NotificationsTracks:
		return noticeTracks
	case settings.NotificationsProblems:
		return noticeProblems
	}
	return noticeOff
}

// sentence starts the recorder's message with a capital, as a
// notification's text.
func sentence(msg string) string {
	r, n := utf8.DecodeRuneInString(msg)
	if n == 0 {
		return msg
	}
	return string(unicode.ToUpper(r)) + msg[n:]
}
