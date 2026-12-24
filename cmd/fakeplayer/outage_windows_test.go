package main

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"

	"github.com/go-ole/go-ole"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/pcm"
)

// The player's audio session is what the capture helper follows: none
// before the player's first stream, as at Record in #802, active while a
// stream plays, sound or zeros, and inactive once the output is lost, the
// session still listed. It plays silence to an output, so it runs only
// with SPYTIFY_FAKE_DEVICE set to part of that output's name, such as
// "CABLE Input".
func TestThePlayersAudioSessionFollowsItsOutput(t *testing.T) {
	device := os.Getenv("SPYTIFY_FAKE_DEVICE")
	if device == "" {
		t.Skip("set SPYTIFY_FAKE_DEVICE to part of an output's name: the test plays silence to it")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		if oe, ok := err.(*ole.OleError); !ok || oe.Code() != 1 {
			t.Fatal(err)
		}
	}
	w, err := openWASAPI(device)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	// A stream this process opened earlier, in another test, leaves its
	// session listed, inactive.
	before := sessionState(t, w.device)
	if before == 1 {
		t.Fatal("this process's session is active before the player plays")
	}
	o := &outage{NoStreamUntilMs: 400, LostAtMs: 1000, Then: thenSilence, GapMs: 600}
	s := &winSink{w: w, out: o, mode: o.mode(0)}
	f := pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.S16LE}
	chunk := capture.Chunk{Format: f, Data: make([]byte, f.FramesFromMs(10)*int64(f.FrameBytes()))}
	playTo := func(ms int64) {
		t.Helper()
		for s.played < time.Duration(ms)*time.Millisecond {
			if err := s.Chunk(context.Background(), chunk); err != nil {
				t.Fatalf("at %v: %v", s.played, err)
			}
		}
	}
	// state waits up to a second for the session to be in state want.
	state := func(what string, want int) {
		t.Helper()
		deadline := time.Now().Add(time.Second)
		for {
			got := sessionState(t, w.device)
			if got == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s, at %v of audio: session state %d, want %d", what, s.played, got, want)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}

	playTo(300)
	if s.streamed {
		t.Fatal("a stream opened before no_stream_until_ms")
	}
	state("before the first stream", before)
	playTo(700)
	state("the first stream", 1)
	playTo(1300)
	state("the output lost", 0)
	playTo(1900)
	state("a stream of zeros", 1)
}
