package ui

import (
	"fmt"
	"path/filepath"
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
	a.win.Resize(fyne.NewSize(920, 760))
	m.SetConn(model.Connected, "")
	m.SetInfo(info())
	m.SetSettings(defaults())
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	for _, id := range []string{"a", "b"} {
		m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: "Neon Harbor", Title: "Midnight Ferry", Album: "Harbor Lights", LengthMs: 338_000}}))
	}
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipIncomplete, RecordedMs: 3_400}))
	m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a", Keepable: true, RecordedMs: 3_400}))
	m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "b", Reason: proto.SkipDuplicate, Path: "/m/Midnight Ferry.flac"}))
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "c", Artist: "Neon Harbor", Title: "Paper Lanterns", LengthMs: 201_000}}))
	a.render()
	want := map[string]string{
		fmt.Sprintf(lang.SkippedFor, lang.ReasonIncomplete): "0:03",
		fmt.Sprintf(lang.SkippedFor, lang.ReasonDuplicate):  "5:38",
	}
	r := a.screens[tabRecord].(*recordScreen)
	seen := 0
	for _, s := range r.list.shown {
		row := texts(s.row.content)
		for status, length := range want {
			if !contains(row, status) {
				continue
			}
			seen++
			lengths := slices.DeleteFunc(slices.Clone(row), func(s string) bool { return s != "0:03" && s != "5:38" })
			if len(lengths) == 0 || slices.ContainsFunc(lengths, func(s string) bool { return s != length }) {
				t.Errorf("the row %q says %q, want %s", status, row, length)
			}
		}
	}
	if seen != len(want) {
		t.Errorf("%d of the %d skipped rows drawn: %q", seen, len(want), texts(a.win.Content()))
	}
}
