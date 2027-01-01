package ui

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/spytify/spytify/internal/ui/link"
)

// startFacts are what a recorder that did not start leaves beside its
// kind: where spytifyd was, whether it ran, how it stopped and what it
// said, with no path. They are nil when no start was made.
func (a *App) startFacts(s link.Start, waited time.Duration) map[string]string {
	if s.At.IsZero() {
		return nil
	}
	facts := map[string]string{
		"start.found":         s.Found,
		"start.in_temp":       strconv.FormatBool(s.InTemp),
		"start.started":       strconv.FormatBool(s.Started),
		"start.exited":        strconv.FormatBool(s.Exited),
		"start.waited_ms":     strconv.FormatInt(waited.Milliseconds(), 10),
		"start.socket_exists": strconv.FormatBool(s.SocketExists),
	}
	if s.Found != "none" {
		facts["start.exe_bytes"] = strconv.FormatInt(s.ExeBytes, 10)
	}
	if s.Err != "" {
		facts["start.error"] = s.Err
	}
	if s.Errno != 0 {
		facts["start.errno"] = strconv.FormatUint(uint64(s.Errno), 10)
	}
	if s.Exited {
		facts["start.exit_code"] = strconv.Itoa(s.ExitCode)
	}
	if s.Started {
		facts["start.stderr"] = lastLines(s.Stderr, 5, 1000)
	}
	if steps := slowSteps(s.Stderr); steps != "" {
		facts["start.slow_steps"] = steps
	}
	if s.Found == "none" {
		facts["start.beside"] = besideText(s.Beside)
	}
	if s.DialErr != "" {
		facts["start.dial_error"] = s.DialErr
	}
	if tail, ok := logSince(filepath.Join(a.opts.StateDir, "spytifyd.log"), s.At); ok {
		facts["start.log_tail"] = lastLines(tail, 20, 2000)
	}
	return facts
}

// launchStartFacts are the facts of a failed start that hold no text of
// their own, for the launch log: every computer sends it, where one in ten
// sends the problem's details (startFacts). They are nil when no start was
// made.
func launchStartFacts(s link.Start, waited time.Duration) map[string]any {
	if s.At.IsZero() {
		return nil
	}
	facts := map[string]any{
		"start.found":         s.Found,
		"start.in_temp":       s.InTemp,
		"start.started":       s.Started,
		"start.exited":        s.Exited,
		"start.socket_exists": s.SocketExists,
		"start.waited_ms":     waited.Milliseconds(),
	}
	if s.Exited {
		facts["start.exit_code"] = s.ExitCode
	}
	if s.Errno != 0 {
		facts["start.errno"] = int64(s.Errno)
	}
	if steps := slowSteps(s.Stderr); steps != "" {
		facts["start.slow_steps"] = steps
	}
	if s.Found == "none" {
		facts["start.beside"] = besideText(s.Beside)
	}
	return facts
}

// slowStepLine is the line of a recorder still in a step of its start or
// of core.info after a few seconds (core.SlowStep), whose id it holds: a
// line of its own whose message starts so, which no line that names a
// track does.
var slowStepLine = regexp.MustCompile(`(?m)^\S+ info +still in ([a-z][a-z-]{0,30}) after [0-9][0-9.a-zµ]*: `)

// slowSteps are the steps the recorder said it was still in, in order and
// each once, such as "records,temp-sweep": what a start that did not answer
// waited on. The ids are the recorder's own, never a name or a path.
func slowSteps(stderr string) string {
	var steps []string
	for _, m := range slowStepLine.FindAllStringSubmatch(stderr, -1) {
		if !slices.Contains(steps, m[1]) {
			steps = append(steps, m[1])
		}
	}
	return strings.Join(steps, ",")
}

// besideText is which other programs of the download were next to the app,
// "none" for none of them.
func besideText(beside []string) string {
	if len(beside) == 0 {
		return "none"
	}
	return strings.Join(beside, ",")
}

// logSince is what spytifyd's log holds from the line written at since on,
// read from its last 64 KiB: the lines of an earlier run, which can name
// tracks, stay out. ok is false with no log.
func logSince(path string, since time.Time) (string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer f.Close()
	const most = 64 << 10
	var from int64
	if fi, err := f.Stat(); err == nil && fi.Size() > most {
		from = fi.Size() - most
	}
	// With the byte before the 64 KiB, a newline when their first line is
	// whole.
	before := min(from, 1)
	b, err := io.ReadAll(io.NewSectionReader(f, from-before, before+most))
	if err != nil {
		return "", false
	}
	lines := strings.Split(string(b), "\n")
	if before > 0 {
		// Up to that newline, or the part of a line the 64 KiB cut.
		lines = lines[1:]
	}
	for i, l := range lines {
		ts, _, _ := strings.Cut(l, " ")
		if at, err := time.Parse(time.RFC3339Nano, ts); err == nil && !at.Before(since) {
			return strings.Join(lines[i:], "\n"), true
		}
	}
	return "", true
}

// lastLines are the last n lines of s, their end kept to max bytes from
// where a character starts: none when no character starts in them.
func lastLines(s string, n, max int) string {
	lines := strings.Split(strings.TrimSpace(strings.ReplaceAll(s, "\r\n", "\n")), "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	s = strings.Join(lines, "\n")
	if len(s) <= max {
		return s
	}
	for cut := len(s) - max; cut < len(s); cut++ {
		if utf8.RuneStart(s[cut]) {
			return s[cut:]
		}
	}
	return ""
}

func startErrorKind(err error) string {
	switch {
	case errors.Is(err, link.ErrInArchive):
		return "in archive"
	case errors.Is(err, errNoAnswer):
		return "no answer"
	case errors.Is(err, link.ErrNoDaemon) || errors.Is(err, exec.ErrNotFound) || errors.Is(err, fs.ErrNotExist):
		return "not found"
	}
	return "failed"
}
