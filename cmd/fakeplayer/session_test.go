package main

import (
	"reflect"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

func TestTheMediaSessionFollowsThePlayer(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	at := func(ms int) time.Time { return t0.Add(time.Duration(ms) * time.Millisecond) }
	song := meta.TrackInfo{Title: "One", Artists: []string{"A"}, LengthMs: 60000}
	other := meta.TrackInfo{Title: "Two", Artists: []string{"B"}, LengthMs: 30000}
	timeline := func(pos, length int64) sessionReport {
		return sessionReport{kind: reportTimeline, positionMs: pos, lengthMs: length}
	}
	status := func(s meta.Status) sessionReport { return sessionReport{kind: reportStatus, status: s} }
	display := func(t meta.TrackInfo) sessionReport { return sessionReport{kind: reportDisplay, track: t} }

	steps := []struct {
		at   int
		ev   meta.Event
		want []sessionReport
	}{
		{0, meta.Event{Kind: meta.TrackChanged, PositionMs: -1}, []sessionReport{display(meta.TrackInfo{}), timeline(0, 0)}},
		{0, meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1}, []sessionReport{timeline(0, 0), status(meta.Stopped)}},
		// The player says it plays, then what.
		{2000, meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: -1}, []sessionReport{timeline(0, 0), status(meta.Playing)}},
		{2000, meta.Event{Kind: meta.TrackChanged, Track: song, PositionMs: 0}, []sessionReport{display(song), timeline(0, 60000)}},
		// Paused 5 s in: the position it stopped at comes first.
		{7000, meta.Event{Kind: meta.StatusChanged, Status: meta.Paused, PositionMs: -1}, []sessionReport{timeline(5000, 60000), status(meta.Paused)}},
		// Paused, the position stays.
		{9000, meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: -1}, []sessionReport{timeline(5000, 60000), status(meta.Playing)}},
		// A pause the timeline places says where.
		{10000, meta.Event{Kind: meta.StatusChanged, Status: meta.Paused, PositionMs: 6100}, []sessionReport{timeline(6100, 60000), status(meta.Paused)}},
		{11000, meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: 6100}, []sessionReport{timeline(6100, 60000), status(meta.Playing)}},
		{12000, meta.Event{Kind: meta.Seeked, Track: song, PositionMs: 40000}, []sessionReport{timeline(40000, 60000)}},
		// Started again: only the position moves.
		{13000, meta.Event{Kind: meta.TrackChanged, Track: song, PositionMs: 0, Restart: true}, []sessionReport{timeline(0, 60000)}},
		{14000, meta.Event{Kind: meta.TrackChanged, Track: other, PositionMs: 0}, []sessionReport{display(other), timeline(0, 30000)}},
		// Never past the item's end.
		{50000, meta.Event{Kind: meta.StatusChanged, Status: meta.Stopped, PositionMs: -1}, []sessionReport{timeline(30000, 30000), status(meta.Stopped)}},
		{50000, meta.Event{Kind: meta.TrackChanged, PositionMs: -1}, []sessionReport{display(meta.TrackInfo{}), timeline(0, 0)}},
		{50000, meta.Event{Kind: meta.VolumeChanged, Volume: 0.5, PositionMs: -1}, nil},
	}
	var s mediaState
	for i, st := range steps {
		if got := s.next(st.ev, at(st.at)); !reflect.DeepEqual(got, st.want) {
			t.Fatalf("step %d (%v at %d ms): got %+v, want %+v", i, st.ev.Kind, st.at, got, st.want)
		}
	}
}
