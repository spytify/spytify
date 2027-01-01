package ui

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"testing"

	"fyne.io/fyne/v2"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// A row skipped as incomplete says how long its take recorded, the length
// Keep anyway's file would have, not its track's whole length; a track
// already recorded, which recorded nothing, says its track's (#1121).
func TestASkippedRowSaysHowLongItsTakeRecorded(t *testing.T) {
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	a.win.Resize(fyne.NewSize(920, 580))
	values := defaults()
	values["output.dir"] = `C:\Users\listener\Music\Spytify`
	values["encode.format"] = "mp3"
	m.SetConn(model.Connected, "")
	m.SetInfo(windowsInfo(proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", OK: true, Detail: "reads what plays through the media session API"}))
	m.SetSettings(values)
	m.Apply(event(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 4242}))
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	track := func(id, title string, ms int64, cover int) proto.Event {
		return event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: "Neon Harbor", Title: title, Album: "Harbor Lights", LengthMs: ms, CoverURL: generatedCover(t, cover)}})
	}
	// A take of 13 s, skipped, then kept with Keep anyway.
	m.Apply(track("a", "Midnight Ferry", 338_000, 1))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipIncomplete, RecordedMs: 13_000}))
	m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a", Keepable: true, RecordedMs: 13_000}))
	m.Keeping("a", true)
	m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a"}))
	m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: "a", Path: `C:\Users\listener\Music\Spytify\Neon Harbor\Midnight Ferry (partial).mp3`, DurationMs: 13_000, Bytes: 330_000, Partial: true}))
	// The same track again, left after 3 s.
	m.Apply(track("b", "Midnight Ferry", 338_000, 1))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "b", Reason: proto.SkipIncomplete, RecordedMs: 3_400}))
	m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "b", Keepable: true, RecordedMs: 3_400}))
	m.Apply(track("c", "Paper Lanterns", 201_000, 2))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "c", Reason: proto.SkipDuplicate, Path: `C:\Users\listener\Music\Spytify\Neon Harbor\Paper Lanterns.mp3`}))
	m.Apply(track("d", "Golden Hour", 254_000, 3))
	a.render()

	want := map[string]string{
		fmt.Sprintf(lang.SkippedFor, lang.ReasonIncomplete): "0:03",
		fmt.Sprintf(lang.SkippedFor, lang.ReasonDuplicate):  "3:21",
	}
	length := regexp.MustCompile(`^\d+:\d\d$`)
	r := a.screens[tabRecord].(*recordScreen)
	seen := 0
	for _, s := range r.list.shown {
		row := texts(s.row.content)
		for status, ms := range want {
			if !contains(row, status) {
				continue
			}
			seen++
			lengths := slices.DeleteFunc(slices.Clone(row), func(s string) bool { return !length.MatchString(s) })
			if len(lengths) == 0 || slices.ContainsFunc(lengths, func(s string) bool { return s != ms }) {
				t.Errorf("the row %q says %q, want %s", status, row, ms)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d of the %d skipped rows drawn: %q", seen, len(want), texts(a.win.Content()))
	}
	snapshot(t, a, "record-skipped-recorded-length")
}
