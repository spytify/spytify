package encode

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"strings"
	"testing"
)

// Characterization: the loudness pass's run, and what measure reads in
// loudnorm's report, as main reads it. ffmpeg is the scripted fake.
func TestMeasureReadsLoudnormsReport(t *testing.T) {
	nan := math.NaN()
	for _, c := range []struct {
		name     string
		loudnorm string
		fail     string
		// want is the loudness read, nil for none; err the error's text,
		// or its start when prefix is set.
		want   *loudness
		err    string
		prefix bool
	}{
		{name: "a report", loudnorm: loudnormReport("-20.00", "-4.00"), want: &loudness{I: -20, TP: -4}},
		{name: "the last of two reports", loudnorm: loudnormReport("-30.00", "-20.00") + loudnormReport("-20.50", "-0.25"), want: &loudness{I: -20.5, TP: -0.25}},
		{name: "a report with nothing around it", loudnorm: `{"input_i":"-9","input_tp":"1.5"}`, want: &loudness{I: -9, TP: 1.5}},
		{name: "-70 LUFS", loudnorm: loudnormReport("-70.00", "-60.00"), want: &loudness{I: -70, TP: -60}},

		// Silence, or near silence: nothing to normalise.
		{name: "silence", loudnorm: loudnormReport("-inf", "-inf")},
		{name: "under -70 LUFS", loudnorm: loudnormReport("-70.01", "-60.00")},
		{name: "a loudness of +inf", loudnorm: loudnormReport("inf", "-1.00")},
		// today: a loudness that is not a number, or none, is taken for
		// silence, whatever the true peak.
		{name: "a loudness that is not a number", loudnorm: loudnormReport("loud", "x")},
		{name: "no loudness", loudnorm: `{"input_tp": "-4.00"}`},
		// today: nan is read as a loudness. loudnorm was not seen to
		// report it: a take with NaN samples reads -inf, silence.
		{name: "a loudness of nan", loudnorm: loudnormReport("nan", "-4.00"), want: &loudness{I: nan, TP: -4}},
		{name: "a true peak of nan", loudnorm: loudnormReport("-20.00", "nan"), want: &loudness{I: -20, TP: nan}},

		// Failures.
		{name: "the pass fails", fail: "loudness", err: "encode: loudness pass: exit status 1: fake: first line\nfake failure"},
		{name: "no report", loudnorm: "", err: "encode: no loudness report in ffmpeg output"},
		{name: "no closing brace", loudnorm: `{"input_i": "-20.00"`, err: "encode: no loudness report in ffmpeg output"},
		{name: "braces the wrong way round", loudnorm: `} "input_i": "-20.00" {`, err: "encode: no loudness report in ffmpeg output"},
		{name: "not JSON", loudnorm: "{input_i}", err: "encode: loudness report: invalid character", prefix: true},
		{name: "numbers, not strings", loudnorm: `{"input_i": -20, "input_tp": -4}`, err: "encode: loudness report: json: cannot unmarshal number", prefix: true},
		{name: "a true peak that is not a number", loudnorm: loudnormReport("-20.00", "x"), err: `encode: loudness report: true peak "x"`},
		{name: "no true peak", loudnorm: `{"input_i": "-20.00"}`, err: `encode: loudness report: true peak ""`},
	} {
		t.Run(c.name, func(t *testing.T) {
			ff, runs := scripted(t, c.loudnorm, c.fail)
			in := filepath.Join(t.TempDir(), "take.wav")
			// measure adds loudnorm to a copy of the filters: the
			// caller's own are left as they were.
			filters := make([]string, 1, 4)
			filters[0] = "atrim=start_sample=441,asetpts=PTS-STARTPTS"
			got, err := ff.measure(context.Background(), Job{In: in, TargetLUFS: -16.5}, filters)
			switch {
			case c.err == "" && err != nil:
				t.Fatalf("error %v", err)
			case c.err != "" && err == nil:
				t.Fatalf("no error, want %q", c.err)
			case c.err != "" && !c.prefix && err.Error() != c.err:
				t.Errorf("error %q, want %q", err, c.err)
			case c.prefix && !strings.HasPrefix(err.Error(), c.err):
				t.Errorf("error %q, want it to start %q", err, c.err)
			}
			if c.fail != "" {
				var re *RunError
				if !errors.As(err, &re) {
					t.Errorf("error %v (%T), want a RunError", err, err)
				}
			}
			same := func(a, b float64) bool { return a == b || math.IsNaN(a) && math.IsNaN(b) }
			switch {
			case (got == nil) != (c.want == nil):
				t.Errorf("read %+v, want %+v", got, c.want)
			case got != nil && (!same(got.I, c.want.I) || !same(got.TP, c.want.TP)):
				t.Errorf("read %+v, want %+v", *got, *c.want)
			}
			if f := filters[:cap(filters)]; f[1] != "" {
				t.Errorf("the caller's filters became %q", f)
			}
			r := runs()
			if len(r) != 1 {
				t.Fatalf("%d runs, want 1", len(r))
			}
			want := "-nostdin -hide_banner -i IN -af atrim=start_sample=441,asetpts=PTS-STARTPTS,loudnorm=I=-16.5:TP=-1.5:LRA=11:print_format=json -f null -"
			if got := cmdline(runArgs(t, r[0]), map[string]string{in: "IN"}); got != want {
				t.Errorf("the pass ran\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// Characterization: with no filter before it, the loudness pass has
// loudnorm alone.
func TestMeasureWithNoFilter(t *testing.T) {
	ff, runs := scripted(t, loudnormReport("-20.00", "-4.00"), "")
	in := filepath.Join(t.TempDir(), "take.wav")
	if _, err := ff.measure(context.Background(), Job{In: in, TargetLUFS: -14}, nil); err != nil {
		t.Fatal(err)
	}
	r := runs()
	want := "-nostdin -hide_banner -i IN -af loudnorm=I=-14:TP=-1.5:LRA=11:print_format=json -f null -"
	if len(r) != 1 || cmdline(runArgs(t, r[0]), map[string]string{in: "IN"}) != want {
		t.Errorf("ran %+v, want once %s", r, want)
	}
}

// Characterization: the gain's edges and what it makes of nan, beside
// TestNormalizeGain's rule.
func TestNormalizeGainEdges(t *testing.T) {
	for _, c := range []struct {
		name      string
		i, tp, db float64
	}{
		{"0.1 LU quieter, peak at the limit: left as is", -14.1, -1.5, 0},
		{"quieter, peak just under the limit: raised to it", -20, -1.75, 0.25},
		{"louder, peak far under the limit: lowered all the same", -10, -30, -4},
	} {
		if got := (loudness{I: c.i, TP: c.tp}).gain(-14); math.Abs(got-c.db) > 1e-9 {
			t.Errorf("%s: %g LUFS, %g dBTP gets %+g dB, want %+g", c.name, c.i, c.tp, got, c.db)
		}
	}
	// today: a loudness or a true peak of nan gives a gain of nan, which
	// no report of loudnorm was seen to give. measure keeps silence,
	// -inf, from getting here.
	for _, ln := range []loudness{{I: math.NaN(), TP: -4}, {I: -20, TP: math.NaN()}} {
		if got := ln.gain(-14); !math.IsNaN(got) {
			t.Errorf("%+v gets %+g dB, want nan as today", ln, got)
		}
	}
}

// Characterization: how far under its target a track ends.
func TestShortfallUnder(t *testing.T) {
	for _, c := range []struct {
		s    Shortfall
		want float64
	}{
		{Shortfall{InputLUFS: -20, GainDB: 2.5, TargetLUFS: -14}, 3.5},
		{Shortfall{InputLUFS: -20, GainDB: 6, TargetLUFS: -14}, 0},
		{Shortfall{InputLUFS: -9, GainDB: -5, TargetLUFS: -14}, 0},
		{Shortfall{InputLUFS: -20, GainDB: 0, TargetLUFS: -14}, 6},
		{Shortfall{InputLUFS: -9, GainDB: 0, TargetLUFS: -14}, -5},
	} {
		if got := c.s.Under(); got != c.want {
			t.Errorf("%+v: %g LU under, want %g", c.s, got, c.want)
		}
	}
	// 0.1 LU under still counts as reached; the test of a shortfall is
	// Under() > reachedLU.
	if reachedLU != 0.1 || TruePeak != -1.5 {
		t.Errorf("reachedLU %g, TruePeak %g; want 0.1 and -1.5", reachedLU, TruePeak)
	}
}
