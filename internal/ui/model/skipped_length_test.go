package model

import (
	"testing"

	"github.com/spytify/spytify/pkg/proto"
)

// A take skipped once it recorded something has how long it recorded: the
// recorder says it with its track.skipped, or, for a take skipped as it
// played, with its track.keepable once it holds it. A track that recorded
// nothing, or one from a recorder that does not say recorded_ms, keeps its
// track's length. A client that connects later, given the events again,
// has the same rows (#1121).
func TestASkippedRowHasHowLongItsTakeRecorded(t *testing.T) {
	events := []proto.Event{
		ev(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}),
		// Left 13 s into its 3 minutes: skipped, then held.
		started(t, "a", "Left"),
		ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "a", Reason: proto.SkipIncomplete, RecordedMs: 13_000}),
		ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a", Keepable: true, RecordedMs: 13_000}),
		// Moved along its track bar: skipped as it played, held once it
		// ended, which lets the take before it go.
		started(t, "b", "Moved"),
		ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "b", Reason: proto.SkipSeeked}),
		started(t, "c", "Sponsored"),
		ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "a"}),
		ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "b", Keepable: true, RecordedMs: 95_000}),
		ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "c", Reason: proto.SkipAd}),
		started(t, "d", "Again"),
		ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "d", Reason: proto.SkipDuplicate, Path: "/m/Again.flac"}),
		started(t, "e", "Older"),
		ev(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: "e", Reason: proto.SkipIncomplete}),
		ev(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: "e", Keepable: true}),
		started(t, "f", "Next"),
	}
	want := map[string]int64{"Left": 13_000, "Moved": 95_000, "Sponsored": 0, "Again": 0, "Older": 0}
	live := New()
	for _, e := range events {
		live.Apply(e)
	}
	late := New()
	late.Replay(events)
	for name, m := range map[string]*Model{"live": live, "replayed": late} {
		rows := m.Snapshot().Rows
		if len(rows) != len(want) {
			t.Fatalf("%s: rows %+v", name, rows)
		}
		for _, r := range rows {
			if r.Status != Skipped || r.DurationMs != want[r.Title] || r.LengthMs != 180_000 {
				t.Errorf("%s: %q skipped as %q, recorded %d ms of %d, want %d", name, r.Title, r.Reason, r.DurationMs, r.LengthMs, want[r.Title])
			}
		}
	}
}
