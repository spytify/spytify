package telemetry

import (
	"errors"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// Only the window app has the bug tracker, on every system and in every
// build: spytifyd, spytify-cli and the fake player hold neither this
// package nor Sentry's, so the recorder sends no report, whether the
// window app started it or not. The window app's first launch, which says
// what is sent and links PRIVACY.md before anything leaves, is all the
// notice there is: a program that ever links Sentry needs one of its own.
func TestOnlyTheWindowAppHasTheBugTracker(t *testing.T) {
	const (
		sentry    = "github.com/getsentry/sentry-go"
		telemetry = "github.com/spytify/spytify/internal/telemetry"
		window    = "github.com/spytify/spytify/cmd/spytify-ui"
	)
	for _, goos := range []string{"windows", "linux", "darwin"} {
		// The download's builds, with -tags release, and a plain go build.
		for _, tags := range []string{"release", ""} {
			// go list compiles nothing: the window app's cgo needs no
			// compiler here.
			cmd := exec.Command("go", "list", "-tags", tags, "-f", "{{.ImportPath}}{{range .Deps}} {{.}}{{end}}", "../../cmd/...")
			cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH=amd64", "CGO_ENABLED=1")
			out, err := cmd.Output()
			if err != nil {
				var exit *exec.ExitError
				if errors.As(err, &exit) {
					err = errors.New(string(exit.Stderr))
				}
				t.Fatalf("go list for %s, tags %q: %v", goos, tags, err)
			}
			var programs, senders []string
			for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
				f := strings.Fields(line)
				programs = append(programs, f[0])
				if slices.Contains(f[1:], sentry) || slices.Contains(f[1:], telemetry) {
					senders = append(senders, f[0])
				}
			}
			if !slices.Contains(programs, "github.com/spytify/spytify/cmd/spytifyd") || !slices.Contains(programs, "github.com/spytify/spytify/cmd/spytify-cli") {
				t.Fatalf("%s, tags %q: listed %v", goos, tags, programs)
			}
			if !slices.Equal(senders, []string{window}) {
				t.Errorf("%s, tags %q: %v link the bug tracker, want only %s", goos, tags, senders, window)
			}
		}
	}
}
