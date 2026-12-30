package encode

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The scripted fake ffmpeg is the test binary started with
// SPYTIFY_FAKE_FFMPEG=script (TestMain). It runs nothing: it notes how it
// was started and answers as ffmpeg would, so that tests can pin the
// arguments a function gives ffmpeg and how it reads what ffmpeg says.

// fakeRun is one run of the scripted fake: its arguments, and the bytes
// of the file it was given as its second input, the cover, if any.
type fakeRun struct {
	Args  []string
	Cover []byte
}

// fakeVersion is the scripted fake's answer to -version.
const fakeVersion = "ffmpeg version 9.9-fake Copyright (c) the fake\r\nbuilt with go\r\n"

// fakeEncoders is the scripted fake's answer to -encoders: ffmpeg's
// legend, then two encoders.
const fakeEncoders = `Encoders:
 V..... = Video
 A..... = Audio
 ------
 A....D libmp3lame           libmp3lame MP3 (MPEG audio layer 3) (codec mp3)
 A....D aac                  AAC (Advanced Audio Coding)
`

// fakeFailure is what a run the scripted fake fails writes to stderr.
const fakeFailure = "fake: first line\nfake failure\n\n"

// scriptedFFmpeg is the scripted fake. Each run adds a fakeRun line to
// SPYTIFY_FAKE_FFMPEG_LOG. It answers -version with fakeVersion and
// -encoders with fakeEncoders; a run with loudnorm, a loudness pass, writes
// SPYTIFY_FAKE_LOUDNORM to stderr. The run SPYTIFY_FAKE_FAIL names,
// "version", "encoders", "loudness" or "encode", writes fakeFailure to
// stderr and exits 1.
func scriptedFFmpeg() int {
	args := os.Args[1:]
	run := fakeRun{Args: args}
	if inputs := inputsOf(args); len(inputs) > 1 {
		run.Cover, _ = os.ReadFile(inputs[1])
	}
	kind := "encode"
	switch {
	case slices.Contains(args, "-version"):
		kind = "version"
	case slices.Contains(args, "-encoders"):
		kind = "encoders"
	case strings.Contains(strings.Join(args, " "), "loudnorm"):
		kind = "loudness"
	}
	if log := os.Getenv("SPYTIFY_FAKE_FFMPEG_LOG"); log != "" {
		line, err := json.Marshal(run)
		if err == nil {
			var f *os.File
			if f, err = os.OpenFile(log, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
				_, err = f.Write(append(line, '\n'))
				f.Close()
			}
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "fake ffmpeg:", err)
			return 2
		}
	}
	if os.Getenv("SPYTIFY_FAKE_FAIL") == kind {
		fmt.Fprint(os.Stderr, fakeFailure)
		return 1
	}
	switch kind {
	case "version":
		fmt.Print(fakeVersion)
	case "encoders":
		fmt.Print(fakeEncoders)
	case "loudness":
		fmt.Fprint(os.Stderr, os.Getenv("SPYTIFY_FAKE_LOUDNORM"))
	}
	return 0
}

// inputsOf is the value of each -i in args.
func inputsOf(args []string) []string {
	var in []string
	for i := 0; i+1 < len(args); i++ {
		if args[i] == "-i" {
			in = append(in, args[i+1])
		}
	}
	return in
}

// scripted makes the scripted fake the ffmpeg of the FFmpeg it returns.
// Its loudness pass reports loudnorm; fail names the run that fails, if
// any. runs gives the runs it made so far.
func scripted(t *testing.T, loudnorm, fail string) (ff *FFmpeg, runs func() []fakeRun) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "runs.jsonl")
	t.Setenv("SPYTIFY_FAKE_FFMPEG", "script")
	t.Setenv("SPYTIFY_FAKE_FFMPEG_LOG", log)
	t.Setenv("SPYTIFY_FAKE_LOUDNORM", loudnorm)
	t.Setenv("SPYTIFY_FAKE_FAIL", fail)
	// A race-built fake would sleep a second as it exits (fakeEncode).
	t.Setenv("GORACE", strings.TrimSpace(os.Getenv("GORACE")+" atexit_sleep_ms=0"))
	return &FFmpeg{Path: exe}, func() []fakeRun {
		t.Helper()
		data, err := os.ReadFile(log)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			t.Fatal(err)
		}
		var list []fakeRun
		for s := bufio.NewScanner(bytes.NewReader(data)); s.Scan(); {
			var r fakeRun
			if err := json.Unmarshal(s.Bytes(), &r); err != nil {
				t.Fatalf("run %q: %v", s.Text(), err)
			}
			list = append(list, r)
		}
		return list
	}
}

// loudnormReport is what ffmpeg's loudnorm writes at the end of a pass
// with print_format=json, for a track of integrated loudness i and true
// peak tp.
func loudnormReport(i, tp string) string {
	return "[Parsed_loudnorm_0 @ 000001d2c3a4b5c0] \n{\n" +
		"\t\"input_i\" : \"" + i + "\",\n" +
		"\t\"input_tp\" : \"" + tp + "\",\n" +
		"\t\"input_lra\" : \"3.10\",\n" +
		"\t\"input_thresh\" : \"-30.21\",\n" +
		"\t\"output_i\" : \"-14.53\",\n" +
		"\t\"output_tp\" : \"-1.50\",\n" +
		"\t\"output_lra\" : \"2.50\",\n" +
		"\t\"output_thresh\" : \"-24.65\",\n" +
		"\t\"normalization_type\" : \"dynamic\",\n" +
		"\t\"target_offset\" : \"0.53\"\n}\n"
}

// cmdline is args as one line, an argument with a space, or none, in
// single quotes, and each argument names has the name it gives it.
func cmdline(args []string, names map[string]string) string {
	out := make([]string, len(args))
	for i, a := range args {
		switch name, ok := names[a]; {
		case ok:
			out[i] = name
		case a == "" || strings.ContainsAny(a, " '"):
			out[i] = "'" + a + "'"
		default:
			out[i] = a
		}
	}
	return strings.Join(out, " ")
}

// runArgs is the arguments a run of FFmpeg.run gave ffmpeg after its own,
// which it checks.
func runArgs(t *testing.T, r fakeRun) []string {
	t.Helper()
	own := []string{"-progress", "pipe:1", "-nostats"}
	if len(r.Args) < len(own) || !slices.Equal(r.Args[:len(own)], own) {
		t.Fatalf("ffmpeg started with %q, want %q first", r.Args, own)
	}
	return r.Args[len(own):]
}
