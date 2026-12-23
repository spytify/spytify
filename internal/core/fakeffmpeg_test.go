package core

import (
	"fmt"
	"hash/crc32"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestMain lets the test binary stand in for ffmpeg, on every system, when
// started with SPYTIFY_FAKE_FFMPEG (see fakeFFmpeg).
func TestMain(m *testing.M) {
	if mode := os.Getenv("SPYTIFY_FAKE_FFMPEG"); mode != "" {
		os.Exit(fakeFFmpeg(mode, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// fakeFFmpeg answers -version and -encoders, notes each run's arguments in
// the file SPYTIFY_FAKE_FFMPEG_LOG, with the checksum of the cover it was given, and moves through the audio as ffmpeg's
// -progress reports it, then writes its output file. "quick" goes to
// SPYTIFY_FAKE_FFMPEG_US microseconds in 2 s; "gate" moves on a little
// every 100 ms until the file SPYTIFY_FAKE_FFMPEG_GATE is there.
func fakeFFmpeg(mode string, args []string) int {
	switch {
	case slices.Contains(args, "-version"):
		fmt.Println("ffmpeg version fake")
		return 0
	case slices.Contains(args, "-encoders"):
		return 0
	}
	if log := os.Getenv("SPYTIFY_FAKE_FFMPEG_LOG"); log != "" {
		f, err := os.OpenFile(log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
		if err == nil {
			fmt.Fprintln(f, strings.Join(args, " ")+coverNote(args))
			f.Close()
		}
	}
	total, _ := strconv.ParseInt(os.Getenv("SPYTIFY_FAKE_FFMPEG_US"), 10, 64)
	gate := os.Getenv("SPYTIFY_FAKE_FFMPEG_GATE")
	for i := int64(1); ; i++ {
		at := i * 10000
		if mode == "quick" {
			at = total * i / 20
		}
		fmt.Printf("out_time_us=%d\nprogress=continue\n", at)
		time.Sleep(100 * time.Millisecond)
		if mode == "quick" && i == 20 {
			break
		}
		if _, err := os.Stat(gate); mode == "gate" && err == nil {
			break
		}
	}
	fmt.Print("progress=end\n")
	if out := args[len(args)-1]; out != "-" {
		if err := os.WriteFile(out, []byte("fake"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	if strings.Contains(strings.Join(args, " "), "loudnorm") {
		fmt.Fprintln(os.Stderr, `{"input_i": "-20.0", "input_tp": "-4.0"}`)
	}
	return 0
}

// coverNote is " cover=<crc32>" of the picture a run attaches, its second
// input, as it reads it when it starts; "" for none.
func coverNote(args []string) string {
	inputs := 0
	for i, a := range args[:len(args)-1] {
		if a != "-i" {
			continue
		}
		if inputs++; inputs == 2 {
			data, err := os.ReadFile(args[i+1])
			if err != nil {
				return " cover=unreadable"
			}
			return fmt.Sprintf(" cover=%08x", crc32.ChecksumIEEE(data))
		}
	}
	return ""
}
