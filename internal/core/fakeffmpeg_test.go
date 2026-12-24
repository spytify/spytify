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
// the file SPYTIFY_FAKE_FFMPEG_LOG, with the checksum of the cover it was
// given, and moves through the audio as ffmpeg's -progress reports it,
// then writes its output file. Its modes:
//   - quick goes to SPYTIFY_FAKE_FFMPEG_US microseconds in 2 s;
//   - gate opens its output file as it starts, as ffmpeg does, then moves
//     on a little every 100 ms until the file SPYTIFY_FAKE_FFMPEG_GATE is
//     there;
//   - stall moves once, then no more until it is stopped;
//   - refuse fails at once a run whose arguments hold
//     SPYTIFY_FAKE_FFMPEG_REFUSE, as ffmpeg refusing an option, and runs
//     the others as gate does;
//   - fail does SPYTIFY_FAKE_FFMPEG_ACTION to its input, "truncate" or
//     "remove", then fails on it, with more lines than an error's text
//     keeps.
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
	out := args[len(args)-1]
	switch mode {
	case "fail":
		return failOn(inputOf(args))
	case "stall":
		fmt.Print("out_time_us=10000\nprogress=continue\n")
		// Stopped long before, unless the watch that stops it is broken.
		time.Sleep(time.Minute)
		return 1
	case "refuse":
		if r := os.Getenv("SPYTIFY_FAKE_FFMPEG_REFUSE"); r != "" && strings.Contains(strings.Join(args, " "), r) {
			fmt.Fprintf(os.Stderr, "Unrecognized option %q\n", r)
			return 1
		}
		mode = "gate"
	}
	if mode == "gate" && out != "-" {
		if err := os.WriteFile(out, nil, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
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
	if out != "-" {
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

// inputOf is a run's first input, "" for none.
func inputOf(args []string) string {
	if i := slices.Index(args, "-i"); i >= 0 && i+1 < len(args) {
		return args[i+1]
	}
	return ""
}

// failOn does SPYTIFY_FAKE_FFMPEG_ACTION to in, then fails as ffmpeg does
// on an input it cannot read: its first lines name what went wrong and the
// file, and 40 more follow.
func failOn(in string) int {
	switch action := os.Getenv("SPYTIFY_FAKE_FFMPEG_ACTION"); action {
	case "truncate":
		if err := os.WriteFile(in, []byte("x"), 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	case "remove":
		if err := os.Remove(in); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	fmt.Fprintln(os.Stderr, "[in#0] Error opening input: Invalid data found when processing input")
	fmt.Fprintf(os.Stderr, "Error opening input file %s.\n", in)
	for i := range 40 {
		fmt.Fprintf(os.Stderr, "what followed %d\n", i)
	}
	return 1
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
