package encode

import (
	"context"
	"errors"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

// Characterization: an ffmpeg that does not start is a RunError named for
// the run, which ffmpeg never reports on. Its text ends with why, ffmpeg
// having written nothing (#1103).
func TestARunThatDoesNotStart(t *testing.T) {
	ff := &FFmpeg{Path: filepath.Join(t.TempDir(), "gone", "ffmpeg.exe")}
	reported := 0
	out, err := ff.run(context.Background(), "what", []string{"-i", "x"}, func(Progress) { reported++ })
	var re *RunError
	if !errors.As(err, &re) {
		t.Fatalf("error %v (%T), want a RunError", err, err)
	}
	if inner := re.Unwrap(); inner == nil || re.Error() != "what: "+inner.Error() {
		t.Errorf("text %q, want %q", re.Error(), "what: <why it did not start>")
	}
	if out != "" || re.Head != "" || reported != 0 {
		t.Errorf("out %q, head %q, %d reports; want none", out, re.Head, reported)
	}
}

// Characterization: a run gives ffmpeg's stderr back, whether it ends
// well or not, and is told where it is from its start.
func TestARunGivesFFmpegsErrorOutput(t *testing.T) {
	ff, runs := scripted(t, "what loudnorm said\r\n", "")
	var reports []Progress
	out, err := ff.run(context.Background(), "what", []string{"-af", "loudnorm"}, func(p Progress) { reports = append(reports, p) })
	if err != nil || out != "what loudnorm said\r\n" {
		t.Errorf("out %q, %v; want loudnorm's words", out, err)
	}
	if len(reports) == 0 || reports[0] != (Progress{}) {
		t.Errorf("reports %+v, want a zero first", reports)
	}
	if r := runs(); len(r) != 1 || strings.Join(r[0].Args, " ") != "-progress pipe:1 -nostats -af loudnorm" {
		t.Errorf("runs %+v", r)
	}

	t.Setenv("SPYTIFY_FAKE_FAIL", "encode")
	out, err = ff.run(context.Background(), "what", []string{"-f", "null", "-"}, nil)
	var re *RunError
	var exit *exec.ExitError
	if !errors.As(err, &re) || !errors.As(err, &exit) {
		t.Fatalf("error %v (%T), want a RunError of an ExitError", err, err)
	}
	if out != fakeFailure || re.Error() != "what: exit status 1: fake: first line\nfake failure" || re.Head != "fake: first line\nfake failure" {
		t.Errorf("out %q, text %q, head %q", out, re.Error(), re.Head)
	}
}

// Characterization: FFmpeg.StallAfter, when over zero, is the stall
// window in place of stallAfter.
func TestStallAfterOverridesTheWindow(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPYTIFY_FAKE_FFMPEG", "hang")
	old := stallAfter
	t.Cleanup(func() { stallAfter = old })
	for _, c := range []struct {
		global, own time.Duration
		want        string
	}{
		{time.Minute, 1500 * time.Millisecond, "what: ffmpeg made no progress for 1.5s, stopped"},
		{time.Second, 0, "what: ffmpeg made no progress for 1s, stopped"},
		{time.Second, -time.Minute, "what: ffmpeg made no progress for 1s, stopped"},
	} {
		stallAfter = c.global
		start := time.Now()
		_, err := (&FFmpeg{Path: exe, StallAfter: c.own}).run(context.Background(), "what", nil, nil)
		if !errors.Is(err, ErrStalled) || err.Error() != c.want {
			t.Errorf("stallAfter %v, StallAfter %v: %v, want %q", c.global, c.own, err, c.want)
		}
		if took := time.Since(start); took > 20*time.Second {
			t.Errorf("stopped after %v", took)
		}
	}
}

// Characterization: a run its caller cancels stops, and is no stall. Its
// error is how ffmpeg ended once stopped: "exit status 1" on Windows,
// "signal: killed" elsewhere; the caller knows its own context.
func TestARunItsCallerCancelsIsNoStall(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("SPYTIFY_FAKE_FFMPEG", "hang")
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err = (&FFmpeg{Path: exe}).run(ctx, "what", nil, nil)
	var exit *exec.ExitError
	if errors.Is(err, ErrStalled) || errors.Is(err, context.DeadlineExceeded) || !errors.As(err, &exit) || err.Error() != "what: "+exit.Error() {
		t.Errorf("error %v, want ffmpeg's exit once stopped", err)
	}
	if took := time.Since(start); took > 20*time.Second {
		t.Errorf("stopped after %v", took)
	}
}

// Characterization: what progress makes of ffmpeg's -progress lines.
func TestProgressReadsOutTimeUs(t *testing.T) {
	for _, c := range []struct {
		name   string
		writes []string
		// done and at are where it is; moved, that it noted a move; buf,
		// what it keeps of a line not ended.
		done  time.Duration
		at    string
		moved bool
		buf   string
	}{
		{"a position", []string{"out_time_us=1500000\n"}, 1500 * time.Millisecond, "1500000", true, ""},
		{"the last of several", []string{"out_time_us=1000\nprogress=continue\nout_time_us=2000\n"}, 2 * time.Millisecond, "2000", true, ""},
		{"N/A before any audio", []string{"out_time_us=N/A\n"}, 0, "N/A", true, ""},
		{"N/A after a position keeps it", []string{"out_time_us=1000\nout_time_us=N/A\n"}, time.Millisecond, "N/A", true, ""},
		{"a negative position", []string{"out_time_us=-23220\n"}, 0, "-23220", true, ""},
		{"a position too large", []string{"out_time_us=99999999999999999999\n"}, 0, "99999999999999999999", true, ""},
		{"a line in pieces", []string{"out_ti", "me_us=2500", "000\nprogress=continue\nout_time"}, 2500 * time.Millisecond, "2500000", true, "out_time"},
		{"CRLF and spaces", []string{"  out_time_us=3000000\r\n"}, 3 * time.Second, "3000000", true, ""},
		{"other keys", []string{"out_time_ms=5000000\nout_time=00:00:05.000000\nprogress=continue\n"}, 0, "", false, ""},
		{"a line not ended", []string{"out_time_us=4000000"}, 0, "", false, "out_time_us=4000000"},
		// today: an empty value is the empty position it starts at: no
		// move.
		{"an empty value", []string{"out_time_us=\n"}, 0, "", false, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := time.Now().Add(-time.Hour)
			p := &progress{last: before}
			for _, w := range c.writes {
				if n, err := p.Write([]byte(w)); n != len(w) || err != nil {
					t.Fatalf("Write(%q) = %d, %v", w, n, err)
				}
			}
			if p.done != c.done || p.at != c.at || p.last.After(before) != c.moved || string(p.buf) != c.buf {
				t.Errorf("done %v, at %q, moved %v, kept %q; want %v, %q, %v, %q", p.done, p.at, p.last.After(before), p.buf, c.done, c.at, c.moved, c.buf)
			}
		})
	}

	// The same position again is no move.
	p := &progress{}
	p.Write([]byte("out_time_us=1000\n"))
	still := time.Now().Add(-time.Hour)
	p.last = still
	p.Write([]byte("out_time_us=1000\n"))
	if !p.last.Equal(still) {
		t.Error("the same position again was taken for a move")
	}
	done, idle := (&progress{done: 3 * time.Second, last: time.Now().Add(-2 * time.Second)}).where()
	if done != 3*time.Second || idle < 2*time.Second || idle > time.Minute {
		t.Errorf("where() = %v, %v; want 3s, about 2s", done, idle)
	}
}

// Characterization: a RunError's text, cause and head. With nothing from
// ffmpeg, the text ends with the cause (#1103).
func TestRunError(t *testing.T) {
	cause := errors.New("exit status 1")
	e := runError("ffmpeg", cause, "first\r\nsecond\r\n")
	if e.Error() != "ffmpeg: exit status 1: first\nsecond" || e.Unwrap() != cause || !errors.Is(e, cause) || e.Head != "first\nsecond" {
		t.Errorf("%q, %v, head %q", e.Error(), e.Unwrap(), e.Head)
	}
	for _, stderr := range []string{"", " \n", "\r\n\r\n"} {
		if e := runError("ffmpeg", cause, stderr); e.Error() != "ffmpeg: exit status 1" || e.Head != "" {
			t.Errorf("stderr %q: %q, head %q", stderr, e.Error(), e.Head)
		}
	}
}

// Characterization: head keeps the first 5 lines and 600 bytes.
func TestHead(t *testing.T) {
	lines := func(n, width int) string {
		var l []string
		for i := range n {
			l = append(l, strings.Repeat(string(rune('a'+i)), width))
		}
		return strings.Join(l, "\n")
	}
	accents := "a" + strings.Repeat("é", 400)
	for _, c := range []struct{ name, in, want string }{
		{"nothing", "", ""},
		{"blank", " \r\n \n", ""},
		{"one line", " one line \n", "one line"},
		{"CRLF", "a\r\nb\r\n", "a\nb"},
		{"5 lines", lines(5, 1), "a\nb\nc\nd\ne"},
		{"5 lines and blanks", lines(5, 1) + "\n\n\n", "a\nb\nc\nd\ne"},
		{"6 lines", lines(6, 1), "a\nb\nc\nd\ne\n..."},
		{"a blank line among 6", "a\n\nc\nd\ne\nf", "a\n\nc\nd\ne\n..."},
		{"600 bytes", strings.Repeat("x", 600), strings.Repeat("x", 600)},
		{"601 bytes", strings.Repeat("x", 601), strings.Repeat("x", 600) + "..."},
		// Lines cut, then bytes: only the bytes' "..." is left.
		{"6 lines of 150 bytes", lines(6, 150), lines(3, 150) + "\n" + strings.Repeat("d", 600-3*151) + "..."},
		{"a character cut at 600 bytes", accents, accents[:599] + "..."},
	} {
		if got := head(c.in); got != c.want {
			t.Errorf("%s: head %q, want %q", c.name, got, c.want)
		}
	}
	if !utf8.ValidString(head(accents)) {
		t.Error("head cut a character")
	}
}

// Characterization: tail keeps the last 600 bytes, cut between characters
// and with CRLF made LF, as head does (#1104).
func TestTail(t *testing.T) {
	accents := strings.Repeat("é", 300) + "a"
	for _, c := range []struct{ name, in, want string }{
		{"nothing", "", ""},
		{"spaces", "  x \n", "x"},
		{"CRLF", "a\r\nb\r\n", "a\nb"},
		{"600 bytes", strings.Repeat("x", 600), strings.Repeat("x", 600)},
		{"601 bytes", "a" + strings.Repeat("b", 600), "..." + strings.Repeat("b", 600)},
		{"749 bytes, 499 once CRLF is LF", strings.Repeat("x\r\n", 250), strings.Repeat("x\n", 249) + "x"},
		{"a character cut at 600 bytes", accents, "..." + accents[2:]},
	} {
		if got := tail(c.in); got != c.want {
			t.Errorf("%s: tail %q, want %q", c.name, got, c.want)
		}
	}
	if len(accents)-600 != 1 || utf8.ValidString(accents[len(accents)-600:]) {
		t.Error("600 bytes from the end cut no character: the case shows nothing")
	}
	if !utf8.ValidString(tail(accents)) {
		t.Error("tail cut a character")
	}
}

// Characterization: how a number is written into a filter.
func TestNum(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want string
	}{
		{6, "6"},
		{2.5, "2.5"},
		{-5, "-5"},
		{-14, "-14"},
		{-23.5, "-23.5"},
		{-1.5, "-1.5"},
		{math.Nextafter(0.3, 1), "0.30000000000000004"},
		{1e21, "1000000000000000000000"},
		{1e-7, "0.0000001"},
		{math.Copysign(0, -1), "-0"},
		{math.NaN(), "NaN"},
		{math.Inf(1), "+Inf"},
	} {
		if got := num(c.v); got != c.want {
			t.Errorf("num(%v) = %q, want %q", c.v, got, c.want)
		}
	}
}
