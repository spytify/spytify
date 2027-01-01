package fake

import (
	"context"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/meta"
)

// An item renamed mid-play (rename_at_ms) is told as the same item, its id
// and length its own, under the other item's title, artist, album, track
// number and cover, that far into it; then it plays on (#1132).
func TestAnItemRenamedMidPlayIsToldAsTheSameItem(t *testing.T) {
	tl := load(t, "renamed-ad")
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	var tracks []meta.Event
	sink := &recSink{onEvent: func(e meta.Event) {
		if e.Kind == meta.TrackChanged {
			tracks = append(tracks, e)
		}
	}}
	if err := p.Run(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	want := "track, status Stopped, audio, status Playing, track Rain on the Pier @0s, audio, track Listen without ads. @0s, audio, track Paper Lanterns @5.1s, audio, track Listen without ads. @0s, audio, track Paper Lanterns @0s, audio, status Stopped, track, audio"
	if got := strings.Join(sink.got, ", "); got != want {
		t.Errorf("the player gave\n%s\nwant\n%s", got, want)
	}
	ad, next, renamed := p.Info(1), p.Info(3), tracks[3].Track
	if renamed.ID != ad.ID || renamed.LengthMs != ad.LengthMs {
		t.Errorf("renamed: id %q, %d ms; want the ad's, %q, %d ms", renamed.ID, renamed.LengthMs, ad.ID, ad.LengthMs)
	}
	if renamed.Title != next.Title || renamed.Album != next.Album || renamed.TrackNumber != next.TrackNumber || renamed.ArtURL != next.ArtURL || renamed.Artist() != next.Artist() {
		t.Errorf("renamed %+v, want the name of %+v", renamed, next)
	}
}

// The media session shows the new name at once, and nothing else: its
// timeline goes on, the item's length and position its own.
func TestTheMediaSessionShowsARenameAndItsTimelineGoesOn(t *testing.T) {
	ad := meta.TrackInfo{ID: "/com/fake/ad/2", Title: "Listen without ads.", Artists: []string{"Sponsor"}, LengthMs: 26776}
	renamed := meta.TrackInfo{ID: ad.ID, Title: "Paper Lanterns", Artists: []string{"Juno Vale"}, Album: "Paper Lanterns", TrackNumber: 1, LengthMs: ad.LengthMs}
	play(t, NewReporter(Behavior{ReportEveryMs: 4500}, t0), []step{
		{0, hear(statusChanged(meta.Playing)), []SessionReport{timeline(0, 0), status(meta.Playing)}},
		{0, hear(trackChanged(ad)), []SessionReport{display(ad), timeline(0, 26776)}},
		{4500, nil, []SessionReport{timeline(4500, 26776)}},
		{5100, hear(meta.Event{Kind: meta.TrackChanged, Track: renamed, PositionMs: 5100}), []SessionReport{display(renamed)}},
		{9000, nil, []SessionReport{timeline(9000, 26776)}},
	})
}

// A rename names another item of the timeline, within the item's audio, in
// an item that neither pauses nor seeks.
func TestARenameOutsideTheTimelineIsRefused(t *testing.T) {
	for name, set := range map[string]func(*Item){
		"itself":        func(it *Item) { it.RenameTo = 1 },
		"no such item":  func(it *Item) { it.RenameTo = 4 },
		"negative item": func(it *Item) { it.RenameTo = -1 },
		"past its end":  func(it *Item) { it.RenameAtMs = it.LengthMs },
		"negative time": func(it *Item) { it.RenameAtMs = -1 },
		"with a pause":  func(it *Item) { it.PauseAtMs, it.PauseMs = 1000, 1000 },
		"with a seek":   func(it *Item) { it.SeekAtMs, it.SeekToMs = 1000, 3000 },
	} {
		tl := load(t, "renamed-ad")
		set(&tl.Items[1])
		if err := tl.validate(); err == nil {
			t.Errorf("%s: the rename was taken", name)
		}
	}
}
