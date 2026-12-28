package fake

import (
	"context"
	"fmt"
	"slices"
	"testing"

	"github.com/spytify/spytify/internal/meta"
)

// stallRec keeps what a player gives, and where in its audio it stood
// still and played on.
type stallRec struct {
	played
	stalls []string
}

func (r *stallRec) Stall(_ context.Context, held bool) error {
	what := "plays on"
	if held {
		what = "held"
	}
	at := r.format.MsFromFrames(int64(len(r.frames) / r.format.FrameBytes()))
	r.stalls = append(r.stalls, fmt.Sprintf("%s at %d ms", what, at))
	return nil
}

// An item with stall_ms is named, then the player stands at its start,
// saying it plays, with zeros, and plays it after: a sink that is a
// Staller is told where. The player itself tells no restart.
func TestAStalledItemPlaysZerosAtItsStart(t *testing.T) {
	tl := load(t, "stalled-ad")
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	got := &stallRec{}
	if err := p.Run(context.Background(), got); err != nil {
		t.Fatal(err)
	}
	// Rain on the Pier plays from 2 s to 22 s; the ad stands 92 s.
	want := []string{"held at 22000 ms", "plays on at 114000 ms"}
	if !slices.Equal(got.stalls, want) {
		t.Fatalf("the player stood %q, want %q", got.stalls, want)
	}
	f, source, err := tl.ItemAudio(1)
	if err != nil {
		t.Fatal(err)
	}
	fb := int64(f.FrameBytes())
	from, to := f.FramesFromMs(22000)*fb, f.FramesFromMs(114000)*fb
	for i, b := range got.frames[from:to] {
		if b != 0 {
			t.Fatalf("sound %d ms into the stall", f.MsFromFrames(int64(i)/fb))
		}
	}
	if string(got.frames[to:to+int64(len(source))]) != string(source) {
		t.Error("the ad's audio does not follow the stall")
	}
	for _, e := range got.events {
		if e.Restart {
			t.Errorf("the player told a restart of %q", e.Track.Title)
		}
	}
}

// What the recorder hears of a stalled item is what the Windows watch
// reads from the player's media session: the same title, playing, dated
// at 0:00 every 4.5 s, read as the item started over at each report. 92 s
// make 20 of them, as in the log of the session stalled-ad reproduces.
// The audio is handed on as it is.
func TestTheWatchHearsAStalledItemStartOverAtEachReport(t *testing.T) {
	tl := load(t, "stalled-ad")
	if tl.session == nil {
		t.Fatal("stalled-ad has no media_session block")
	}
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	plain := &played{}
	if err := p.Run(context.Background(), plain); err != nil {
		t.Fatal(err)
	}
	if p, err = NewPlayer(tl, false); err != nil {
		t.Fatal(err)
	}
	got := &played{}
	sink := newSessionSink(got, *tl.session)
	if err := p.Run(context.Background(), sink); err != nil {
		t.Fatal(err)
	}
	if err := sink.flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if string(got.frames) != string(plain.frames) {
		t.Error("the audio through the media session is not the player's")
	}
	var named []string
	restarts := 0
	for _, e := range got.events {
		switch {
		case e.Kind != meta.TrackChanged, e.Track.Empty():
			// Nothing plays before the first item and after the last.
		case e.Restart:
			restarts++
			if e.Track.Title != "LISTEN NOW" {
				t.Errorf("%q started over", e.Track.Title)
			}
		default:
			named = append(named, e.Track.Title)
		}
	}
	if want := []string{"Rain on the Pier", "LISTEN NOW", "Paper Lanterns"}; !slices.Equal(named, want) {
		t.Errorf("the watch named %q, want %q", named, want)
	}
	if restarts != 20 {
		t.Errorf("the ad started over %d times, want 20", restarts)
	}
}
