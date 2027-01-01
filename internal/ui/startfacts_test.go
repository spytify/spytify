package ui

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/ui/link"
)

// The tests of this file pin, input by input, what a recorder that did not
// start leaves for the bug tracker today: the problem's facts, the launch
// log's, and the helpers they are made with.

// startedAt is the time a test start began.
var startedAt = time.Date(2026, 12, 30, 10, 0, 0, 0, time.UTC)

// logStamp is a line of spytifyd's log written d after startedAt.
func logStamp(d time.Duration, msg string) string {
	return startedAt.Add(d).Format(time.RFC3339Nano) + " " + msg
}

// The problem's facts say where spytifyd was, whether it ran, how it
// stopped and what it said, each only when there is something to say, but
// for its stderr once it started, empty or not.
func TestTheStartFactsOfEachStart(t *testing.T) {
	a, _, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	base := map[string]string{
		"start.found": "next to the app", "start.in_temp": "false", "start.started": "false", "start.exited": "false",
		"start.waited_ms": "1500", "start.socket_exists": "false", "start.exe_bytes": "0",
	}
	with := func(extra map[string]string, drop ...string) map[string]string {
		m := maps.Clone(base)
		maps.Copy(m, extra)
		for _, k := range drop {
			delete(m, k)
		}
		return m
	}
	slow := logStamp(0, "info  still in records after 3s: reading the list of tracks")
	for _, c := range []struct {
		name  string
		start link.Start
		want  map[string]string
	}{
		{"no start", link.Start{Found: "none", Started: true}, nil},
		{"found next to the app", link.Start{At: startedAt, Found: "next to the app"}, base},
		// today: spytifyd's size, which PRIVACY.md does not list (#1111).
		{"found on PATH, its size", link.Start{At: startedAt, Found: "PATH", ExeBytes: 9 << 20},
			with(map[string]string{"start.found": "PATH", "start.exe_bytes": "9437184"})},
		{"found nowhere", link.Start{At: startedAt, Found: "none", ExeBytes: 5},
			with(map[string]string{"start.found": "none", "start.beside": "none"}, "start.exe_bytes")},
		{"found nowhere, the others beside", link.Start{At: startedAt, Found: "none", Beside: []string{"spytify-cli", "spytify-tap"}},
			with(map[string]string{"start.found": "none", "start.beside": "spytify-cli,spytify-tap"}, "start.exe_bytes")},
		{"refused", link.Start{At: startedAt, Found: "next to the app", Err: "fork/exec: Access is denied.", Errno: 5},
			with(map[string]string{"start.error": "fork/exec: Access is denied.", "start.errno": "5"})},
		{"started, said nothing", link.Start{At: startedAt, Found: "next to the app", Started: true},
			with(map[string]string{"start.started": "true", "start.stderr": ""})},
		{"started, stopped at once", link.Start{At: startedAt, Found: "next to the app", Started: true, Exited: true, ExitCode: 0, Stderr: "a\r\nb\r\n"},
			with(map[string]string{"start.started": "true", "start.exited": "true", "start.exit_code": "0", "start.stderr": "a\nb"})},
		{"stopped with a code below 0", link.Start{At: startedAt, Found: "next to the app", Started: true, Exited: true, ExitCode: -1},
			with(map[string]string{"start.started": "true", "start.exited": "true", "start.exit_code": "-1", "start.stderr": ""})},
		{"started, still in a step", link.Start{At: startedAt, Found: "next to the app", Started: true, Stderr: slow},
			with(map[string]string{"start.started": "true", "start.stderr": slow, "start.slow_steps": "records"})},
		// Only a start that ran has a stderr; the steps are read all the same.
		{"a stderr, not started", link.Start{At: startedAt, Found: "next to the app", Stderr: slow},
			with(map[string]string{"start.slow_steps": "records"})},
		// today: why the last dial failed, which PRIVACY.md does not list (#1111).
		{"in the temporary folder, its socket there, the dial refused",
			link.Start{At: startedAt, Found: "next to the app", InTemp: true, SocketExists: true, DialErr: "connect: connection refused"},
			with(map[string]string{"start.in_temp": "true", "start.socket_exists": "true", "start.dial_error": "connect: connection refused"})},
	} {
		if got := a.startFacts(c.start, 1500*time.Millisecond); !maps.Equal(got, c.want) {
			t.Errorf("%s:\n got %v\nwant %v", c.name, got, c.want)
		}
	}
}

// With spytifyd's log there, the problem holds its last 20 lines from the
// start on, 2000 bytes at most; empty when none was written since.
func TestTheStartFactsHoldTheLogOfTheStart(t *testing.T) {
	a, _, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	log := filepath.Join(a.opts.StateDir, "spytifyd.log")
	s := link.Start{At: startedAt, Found: "next to the app"}
	var lines []string
	lines = append(lines, logStamp(-time.Minute, "info  saved Air - Playground Love"))
	for i := range 25 {
		lines = append(lines, logStamp(time.Duration(i)*time.Millisecond, fmt.Sprintf("info  line %d", i)))
	}
	for _, c := range []struct {
		name string
		log  string
		want string
		ok   bool
	}{
		{"no log", "", "", false},
		{"no line since the start", logStamp(-time.Second, "info  saved Air - Playground Love") + "\n", "", true},
		{"25 lines since", strings.Join(lines, "\n") + "\n", strings.Join(lines[6:], "\n"), true},
		{"a long line", logStamp(0, strings.Repeat("x", 3000)) + "\n", strings.Repeat("x", 2000), true},
	} {
		os.Remove(log)
		if c.log != "" {
			if err := os.WriteFile(log, []byte(c.log), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		tail, ok := a.startFacts(s, 0)["start.log_tail"]
		if tail != c.want || ok != c.ok {
			t.Errorf("%s: log tail %v %q, want %v %q", c.name, ok, tail, c.ok, c.want)
		}
	}
}

// The launch log's facts are those of the problem that hold no text of
// their own, typed: no size, error, stderr, dial error or log.
func TestTheLaunchStartFactsOfEachStart(t *testing.T) {
	base := map[string]any{
		"start.found": "next to the app", "start.in_temp": false, "start.started": false, "start.exited": false,
		"start.socket_exists": false, "start.waited_ms": int64(1500),
	}
	with := func(extra map[string]any) map[string]any {
		m := maps.Clone(base)
		maps.Copy(m, extra)
		return m
	}
	slow := logStamp(0, "info  still in temp-sweep after 3s: looking for temporary files")
	for _, c := range []struct {
		name  string
		start link.Start
		want  map[string]any
	}{
		{"no start", link.Start{Found: "none"}, nil},
		{"found next to the app", link.Start{At: startedAt, Found: "next to the app", ExeBytes: 9 << 20, Err: "x", DialErr: "y", Stderr: "z"}, base},
		{"found nowhere", link.Start{At: startedAt, Found: "none"}, with(map[string]any{"start.found": "none", "start.beside": "none"})},
		{"found nowhere, one beside", link.Start{At: startedAt, Found: "none", Beside: []string{"spytify-cli"}},
			with(map[string]any{"start.found": "none", "start.beside": "spytify-cli"})},
		{"refused", link.Start{At: startedAt, Found: "PATH", Errno: 4551}, with(map[string]any{"start.found": "PATH", "start.errno": int64(4551)})},
		{"stopped", link.Start{At: startedAt, Found: "next to the app", Started: true, Exited: true, ExitCode: 3},
			with(map[string]any{"start.started": true, "start.exited": true, "start.exit_code": 3})},
		{"still in a step", link.Start{At: startedAt, Found: "next to the app", Started: true, Stderr: slow},
			with(map[string]any{"start.started": true, "start.slow_steps": "temp-sweep"})},
		{"in the temporary folder, its socket there", link.Start{At: startedAt, Found: "next to the app", InTemp: true, SocketExists: true},
			with(map[string]any{"start.in_temp": true, "start.socket_exists": true})},
	} {
		if got := launchStartFacts(c.start, 1500*time.Millisecond); !maps.Equal(got, c.want) {
			t.Errorf("%s:\n got %#v\nwant %#v", c.name, got, c.want)
		}
	}
}

// The slow steps are the ids of the lines a recorder logs while still in a
// step, each once, in order: a line of its own, at info, whose message
// starts so, the id in lower case, 31 characters at most.
func TestSlowStepsAreTheStepsTheRecorderSaidItWasIn(t *testing.T) {
	ts := startedAt.Format(time.RFC3339Nano)
	for _, c := range []struct {
		stderr string
		want   string
	}{
		{"", ""},
		{ts + " info  still in records after 3s: reading", "records"},
		{ts + " info still in records after 3s: reading", "records"},
		{ts + " info  still in records after 1m2.5s: reading", "records"},
		{ts + " info  still in records after 350ms: reading\r\n" + ts + " info  still in temp-sweep after 2µs: x\r\n", "records,temp-sweep"},
		{ts + " info  still in temp-sweep after 3s: x\n" + ts + " info  still in records after 3s: x\n" + ts + " info  still in temp-sweep after 6s: x", "temp-sweep,records"},
		{ts + " debug still in records after 3s: reading", ""},
		{ts + " error still in records after 3s: reading", ""},
		{ts + " info  still in Records after 3s: reading", ""},
		{ts + " info  still in records after 3s reading", ""},
		{ts + " info  still in records after s: reading", ""},
		{" " + ts + " info  still in records after 3s: reading", ""},
		{ts + " info  saved still in love after midnight: 4m0s", ""},
		{ts + " info  saved " + ts + " info  still in records after 3s: x", ""},
		{ts + " info  still in " + strings.Repeat("a", 31) + " after 3s: x", strings.Repeat("a", 31)},
		{ts + " info  still in " + strings.Repeat("a", 32) + " after 3s: x", ""},
		{ts + " info  still in core-info after 3s: x", "core-info"},
		{ts + " info  still in -records after 3s: x", ""},
	} {
		if got := slowSteps(c.stderr); got != c.want {
			t.Errorf("slowSteps(%q) = %q, want %q", c.stderr, got, c.want)
		}
	}
}

// besideText is the programs beside the app, "none" for none.
func TestBesideTextNamesTheProgramsBesideTheApp(t *testing.T) {
	for _, c := range []struct {
		beside []string
		want   string
	}{
		{nil, "none"},
		{[]string{}, "none"},
		{[]string{"spytify-cli"}, "spytify-cli"},
		{[]string{"spytify-cli", "spytify-tap"}, "spytify-cli,spytify-tap"},
	} {
		if got := besideText(c.beside); got != c.want {
			t.Errorf("besideText(%q) = %q, want %q", c.beside, got, c.want)
		}
	}
}

// logSince is the log from its first line written at since or later on,
// read from its last 64 KiB, whose first line is left out when they cut
// it; ok is false when it cannot be read.
func TestLogSinceKeepsTheLinesOfTheStart(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "spytifyd.log")
	old := logStamp(-time.Second, "info  saved Air - Playground Love")
	const most = 64 << 10
	first, second := logStamp(0, "info  first")+"\n", logStamp(0, "info  second")+"\n"
	// filler is n bytes of old lines, the last one ending in a newline.
	filler := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			b.WriteString(old + "\n")
		}
		s := b.String()
		return s[len(s)-n:]
	}
	for _, c := range []struct {
		name string
		log  string
		want string
		ok   bool
	}{
		{name: "no log"},
		{name: "an empty log", log: " ", ok: true},
		{name: "no line since", log: old + "\n" + old + "\n", ok: true},
		{name: "a line at since", log: old + "\n" + logStamp(0, "info  a") + "\n" + logStamp(time.Second, "info  b") + "\n",
			want: logStamp(0, "info  a") + "\n" + logStamp(time.Second, "info  b") + "\n", ok: true},
		{name: "a line after since", log: old + "\n" + logStamp(time.Nanosecond, "info  a"), want: logStamp(time.Nanosecond, "info  a"), ok: true},
		{name: "lines without a time, before and after", log: "panic: boom\n" + logStamp(0, "info  a") + "\ngoroutine 1\n" + old + "\n",
			want: logStamp(0, "info  a") + "\ngoroutine 1\n" + old + "\n", ok: true},
		{name: "another zone", log: startedAt.In(time.FixedZone("", -5*3600)).Format(time.RFC3339Nano) + " info  a\n", want: startedAt.In(time.FixedZone("", -5*3600)).Format(time.RFC3339Nano) + " info  a\n", ok: true},
		{name: "a time to the second", log: startedAt.Format(time.RFC3339) + " info  a\n", want: startedAt.Format(time.RFC3339) + " info  a\n", ok: true},
		{name: "a time with no zone", log: "2026-12-30T10:00:00 info  a\n", ok: true},
		{name: "CRLF", log: old + "\r\n" + logStamp(0, "info  a") + "\r\n", want: logStamp(0, "info  a") + "\r\n", ok: true},
		{name: "longer than 64 KiB", log: filler(80<<10) + logStamp(0, "info  a") + "\n", want: logStamp(0, "info  a") + "\n", ok: true},
		// The byte before the 64 KiB is a newline: their first line is whole (#1113).
		{name: "a line that starts the last 64 KiB", log: old + "\n" + first + second + filler(most-len(first+second)),
			want: first + second + filler(most-len(first+second)), ok: true},
		{name: "a line that starts the log, 64 KiB and a byte long", log: "\n" + first + second + filler(most-len(first+second)),
			want: first + second + filler(most-len(first+second)), ok: true},
		// The 64 KiB begin a byte into a line: it is cut, and left out.
		{name: "a line that the last 64 KiB cut", log: old + "\n" + first + second + filler(most-len(first+second)+1),
			want: second + filler(most-len(first+second)+1), ok: true},
		{name: "a CRLF that the last 64 KiB cut", log: old + "\r\n" + first + second + filler(most-len(first+second)-1),
			want: first + second + filler(most-len(first+second)-1), ok: true},
	} {
		os.Remove(path)
		if c.log != "" {
			if err := os.WriteFile(path, []byte(strings.TrimPrefix(c.log, " ")), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		got, ok := logSince(path, startedAt)
		if got != c.want || ok != c.ok {
			t.Errorf("%s: %v %.200q, want %v %.200q", c.name, ok, got, c.ok, c.want)
		}
	}
	// A folder in its place cannot be read.
	if got, ok := logSince(dir, startedAt); got != "" || ok {
		t.Errorf("a folder: %v %q", ok, got)
	}
}

// lastLines is the last n lines of a text, CRLF made LF and its ends
// trimmed, then its last max bytes, cut where a character starts: never
// more than max bytes.
func TestLastLinesKeepsTheEndOfAText(t *testing.T) {
	for _, c := range []struct {
		s      string
		n, max int
		want   string
	}{
		{"", 5, 1000, ""},
		{"a", 5, 1000, "a"},
		{"a\nb\nc", 5, 1000, "a\nb\nc"},
		{"a\nb\nc\nd\ne\nf\n", 5, 1000, "b\nc\nd\ne\nf"},
		{"a\r\nb\r\nc\r\n", 2, 1000, "b\nc"},
		{"\n\n  a\n\nb  \n\n", 5, 1000, "a\n\nb"},
		{"a\nb\nc", 1, 1000, "c"},
		{"abcdef", 5, 3, "def"},
		{"abcdef", 5, 6, "abcdef"},
		{"ab\ncd", 5, 4, "b\ncd"},
		{"aé", 5, 2, "é"},
		{"aéb", 5, 2, "b"},
		{"abc€", 5, 3, "€"},
		// With no character starting in the last max bytes, none of it (#1114).
		{"aé", 5, 1, ""},
		{"abc€", 5, 2, ""},
		{"a" + strings.Repeat("\x80", 1500), 5, 1000, ""},
		{"a" + strings.Repeat("\x80", 999) + "b", 5, 1000, "b"},
		{"a", 5, 0, ""},
	} {
		if got := lastLines(c.s, c.n, c.max); got != c.want {
			t.Errorf("lastLines(%q, %d, %d) = %q, want %q", c.s, c.n, c.max, got, c.want)
		}
	}
}

// A failed start's kind follows the first error it wraps: in an archive,
// no answer, not found, or failed for anything else, nil included.
func TestStartErrorKindOfEachError(t *testing.T) {
	for _, c := range []struct {
		err  error
		want string
	}{
		{nil, "failed"},
		{link.ErrInArchive, "in archive"},
		{fmt.Errorf("start: %w", link.ErrInArchive), "in archive"},
		{errNoAnswer, "no answer"},
		{link.ErrNoDaemon, "not found"},
		{exec.ErrNotFound, "not found"},
		{&exec.Error{Name: "spytifyd", Err: exec.ErrNotFound}, "not found"},
		{fs.ErrNotExist, "not found"},
		{fmt.Errorf("start: %w", fs.ErrNotExist), "not found"},
		{errors.Join(link.ErrNoDaemon, errNoAnswer), "no answer"},
		{errors.Join(errNoAnswer, link.ErrInArchive), "in archive"},
		{fs.ErrPermission, "failed"},
		{errors.New("not found"), "failed"},
	} {
		if got := startErrorKind(c.err); got != c.want {
			t.Errorf("startErrorKind(%v) = %q, want %q", c.err, got, c.want)
		}
	}
}
