package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/pcm"
)

func TestTheTimelinesAudioOutputBlockSaysHowTheOutputGoesAway(t *testing.T) {
	load := func(block string) (*outage, error) {
		t.Helper()
		path := filepath.Join(t.TempDir(), "tl.json")
		body := `{"items": [{"title": "A", "length_ms": 8000}]` + block + `}`
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		return loadOutage(path)
	}
	if o, err := load(""); err != nil || o != nil {
		t.Fatalf("no block: %+v, %v; want none", o, err)
	}
	for block, want := range map[string]outage{
		`{"lost_at_ms": 3000}`:                    {LostAtMs: 3000, Then: thenStop},
		`{"lost_at_ms": 3000, "then": "silence"}`: {LostAtMs: 3000, Then: thenSilence},

		`{"lost_at_ms": 3000, "then": "move", "gap_ms": 1500, "to": "CABLE Input"}`:        {LostAtMs: 3000, Then: thenMove, GapMs: 1500, To: "CABLE Input"},
		`{"lost_at_ms": 3000, "then": "silence", "gap_ms": 200, "session_says": "paused"}`: {LostAtMs: 3000, Then: thenSilence, GapMs: 200, SessionSays: "paused"},
		`{"lost_at_ms": 3000, "then": "stop", "session_says": "playing"}`:                  {LostAtMs: 3000, Then: thenStop, SessionSays: "playing"},
		`{"no_stream_until_ms": 12000}`:                                                    {NoStreamUntilMs: 12000},
		`{"no_stream_until_ms": 2000, "lost_at_ms": 5000, "then": "move", "gap_ms": 1000}`: {NoStreamUntilMs: 2000, LostAtMs: 5000, Then: thenMove, GapMs: 1000},
	} {
		o, err := load(`, "audio_output": ` + block)
		if err != nil || o == nil || *o != want {
			t.Errorf("%s: %+v, %v; want %+v", block, o, err, want)
		}
	}
	for block, want := range map[string]string{
		`{"lost_at": 3000}`:          "unknown field",
		`{"then": "stop"}`:           "it needs no_stream_until_ms or lost_at_ms above 0",
		`{}`:                         "it needs no_stream_until_ms or lost_at_ms above 0",
		`{"no_stream_until_ms": -1}`: "no_stream_until_ms is negative",
		`{"lost_at_ms": -5}`:         "lost_at_ms is negative",
		`{"no_stream_until_ms": 2000, "then": "move", "gap_ms": 500}`: "are for lost_at_ms",
		`{"no_stream_until_ms": 2000, "session_says": "paused"}`:      "are for lost_at_ms",
		`{"no_stream_until_ms": 5000, "lost_at_ms": 5000}`:            "lost_at_ms must come after no_stream_until_ms",
		`{"lost_at_ms": 3000, "then": "later"}`:                       "none of stop, silence, move",
		`{"lost_at_ms": 3000, "then": "stop", "gap_ms": 500}`:         "gap_ms is for silence and move",
		`{"lost_at_ms": 3000, "then": "move"}`:                        "a move needs gap_ms above 0",
		`{"lost_at_ms": 3000, "then": "silence", "gap_ms": -1}`:       "gap_ms is negative",
		`{"lost_at_ms": 3000, "then": "silence", "to": "CABLE"}`:      "to is for move",
		`{"lost_at_ms": 3000, "session_says": "stopped"}`:             "neither playing nor paused",
	} {
		_, err := load(`, "audio_output": ` + block)
		if err == nil || !strings.Contains(err.Error(), want) || !strings.Contains(err.Error(), "audio_output") {
			t.Errorf("%s: %v; want an audio_output error that says %q", block, err, want)
		}
	}
}

func TestTheOutputGoesAwayAtTheFrameItIsLostAt(t *testing.T) {
	f := pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.S16LE}
	chunk := f.FramesFromMs(20)
	// Each case plays 20 ms chunks from 0 to 6 s and says which parts of
	// the audio, in frames, go where.
	for name, c := range map[string]struct {
		o    *outage
		want []part
	}{
		"no block": {nil, []part{{288000, modePlays}}},
		"stop": {&outage{LostAtMs: 3010, Then: thenStop},
			[]part{{144480, modePlays}, {143520, modeLost}}},
		"silence at once": {&outage{LostAtMs: 3010, Then: thenSilence},
			[]part{{144480, modePlays}, {143520, modeZeros}}},
		"silence after a gap": {&outage{LostAtMs: 3010, Then: thenSilence, GapMs: 1500},
			[]part{{144480, modePlays}, {72000, modeLost}, {71520, modeZeros}}},
		"move": {&outage{LostAtMs: 3010, Then: thenMove, GapMs: 1500},
			[]part{{144480, modePlays}, {72000, modeLost}, {71520, modePlays}}},
		"no stream until": {&outage{NoStreamUntilMs: 2010},
			[]part{{96480, modeLost}, {191520, modePlays}}},
		"no stream until, then a move": {&outage{NoStreamUntilMs: 1000, LostAtMs: 3010, Then: thenMove, GapMs: 1500},
			[]part{{48000, modeLost}, {96480, modePlays}, {72000, modeLost}, {71520, modePlays}}},
	} {
		var got []part
		var played time.Duration
		for range 300 {
			for _, p := range c.o.split(played, f, chunk) {
				if k := len(got); k > 0 && got[k-1].mode == p.mode {
					got[k-1].frames += p.frames
				} else {
					got = append(got, p)
				}
			}
			played += framesDuration(f, chunk)
		}
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %v; want %v", name, got, c.want)
		}
	}
}

func TestAChunkIsSplitWhereTheOutputChanges(t *testing.T) {
	f := pcm.Format{Rate: 44100, Channels: 2, Sample: pcm.S16LE}
	o := &outage{LostAtMs: 1000, Then: thenMove, GapMs: 5}
	// 1 s of audio has played but 10 ms: the next 20 ms hold the loss at
	// 10 ms and the stream back 5 ms later.
	got := o.split(990*time.Millisecond, f, 882)
	want := []part{{441, modePlays}, {221, modeLost}, {220, modePlays}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%v; want %v", got, want)
	}
	if got := o.split(2*time.Second, f, 882); !reflect.DeepEqual(got, []part{{882, modePlays}}) {
		t.Fatalf("after the move: %v", got)
	}
}

func TestTheFakePlayerSaysHowItsOutputGoesAway(t *testing.T) {
	for o, want := range map[outage]string{
		{LostAtMs: 3000, Then: thenStop}:                                    "its output lost at 3000 ms of audio, for good",
		{LostAtMs: 3000, Then: thenSilence}:                                 "its output lost at 3000 ms of audio, then a stream of zeros 0 ms after",
		{LostAtMs: 3000, Then: thenMove, GapMs: 800, SessionSays: "paused"}: "its output lost at 3000 ms of audio, then back 800 ms after, its media session saying paused while lost",
		{NoStreamUntilMs: 12000}:                                            "no stream until 12000 ms of audio",
		{NoStreamUntilMs: 1000, LostAtMs: 3000, Then: thenStop}:             "no stream until 1000 ms of audio; its output lost at 3000 ms of audio, for good",
	} {
		if got := o.String(); got != want {
			t.Errorf("%q; want %q", got, want)
		}
	}
}
