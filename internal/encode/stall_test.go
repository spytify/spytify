package encode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/pcm"
)

// TestMain lets the test binary stand in for ffmpeg: started with
// SPYTIFY_FAKE_FFMPEG, it hangs without a word, or moves slowly or quickly
// through the audio, reporting its position as ffmpeg's -progress does.
// A quick loudness pass ends with loudnorm's report. "version" answers
// -version with the path it was started by. "script" is scriptedFFmpeg.
func TestMain(m *testing.M) {
	switch os.Getenv("SPYTIFY_FAKE_FFMPEG") {
	case "script":
		os.Exit(scriptedFFmpeg())
	case "version":
		fmt.Println("ffmpeg version at " + os.Args[0])
		os.Exit(0)
	case "quick":
		for i := 1; i <= 8; i++ {
			fmt.Printf("out_time_us=%d\nprogress=continue\n", i*250000)
			time.Sleep(100 * time.Millisecond)
		}
		fmt.Print("progress=end\n")
		if strings.Contains(strings.Join(os.Args, " "), "loudnorm") {
			fmt.Fprintln(os.Stderr, `{"input_i": "-20.0", "input_tp": "-4.0"}`)
		}
		os.Exit(0)
	case "hang":
		time.Sleep(time.Minute)
		os.Exit(0)
	case "slow":
		for i := 1; i <= 35; i++ {
			fmt.Printf("out_time_us=%d\nprogress=continue\n", i*500000)
			time.Sleep(200 * time.Millisecond)
		}
		fmt.Print("progress=end\n")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// fakeEncode encodes a job with the fake ffmpeg in mode; set changes the
// job first.
func fakeEncode(t *testing.T, mode string, set ...func(*Job)) (time.Duration, error) {
	t.Helper()
	t.Setenv("SPYTIFY_FAKE_FFMPEG", mode)
	// A race-built binary sleeps a second as it exits (the race detector's
	// atexit_sleep_ms), which a real ffmpeg does not: still after its last
	// line, the fake would read as an ffmpeg that stopped moving.
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	// Wide enough for a race-built test binary to start under load.
	old := stallAfter
	stallAfter = 3 * time.Second
	t.Cleanup(func() { stallAfter = old })
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	j := Job{In: filepath.Join(dir, "in.wav"), Out: filepath.Join(dir, "out.mp3.part"), Format: "mp3", BitrateKbps: 320, Source: pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.F32LE}}
	for _, f := range set {
		f(&j)
	}
	start := time.Now()
	_, err = (&FFmpeg{Path: exe}).Encode(context.Background(), j)
	return time.Since(start), err
}

// An ffmpeg that stops moving through the audio is stopped, and says so.
func TestAStalledFFmpegIsStopped(t *testing.T) {
	took, err := fakeEncode(t, "hang")
	if !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v, want ErrStalled", err)
	}
	if took > 20*time.Second {
		t.Errorf("stopped after %v", took)
	}
}

// An ffmpeg that moves, however slowly, is never stopped: a long track on
// a slow computer outlasts any fixed deadline (#956).
func TestASlowFFmpegThatMovesIsNotStopped(t *testing.T) {
	took, err := fakeEncode(t, "slow")
	if err != nil {
		t.Fatal(err)
	}
	if took < 2*stallAfter {
		t.Fatalf("the fake ran %v, not longer than the stall window", took)
	}
}
