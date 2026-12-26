package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeCode begins the name of each function of internal/fake, which a Go
// program keeps for its stack traces, stripped or not.
const fakeCode = "github.com/spytify/spytify/internal/fake."

// The scripts that build the download build spytifyd with -tags release,
// which leaves the fake player out: none of internal/fake is in the
// program, and it refuses --fake as a flag it does not know rather than
// record nothing. Built the same way without the tag, it keeps them.
func TestAReleaseBuildHasNoFakePlayer(t *testing.T) {
	dir := t.TempDir()
	build := func(name string, tags ...string) (string, []byte) {
		t.Helper()
		exe := filepath.Join(dir, name)
		if runtime.GOOS == "windows" {
			exe += ".exe"
		}
		// As scripts/build-*.sh build it, stripped.
		args := append([]string{"build", "-trimpath", "-ldflags", "-s -w", "-o", exe}, tags...)
		cmd := exec.Command("go", append(args, ".")...)
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", strings.Join(tags, " "), err, out)
		}
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		return exe, b
	}

	if _, dev := build("dev"); !bytes.Contains(dev, []byte(fakeCode)) {
		t.Fatalf("a build without the tag holds no %s: the check below proves nothing", fakeCode)
	}
	release, b := build("release", "-tags", "release")
	if n := bytes.Count(b, []byte(fakeCode)); n > 0 {
		t.Errorf("the release build holds %d names that begin with %s", n, fakeCode)
	}

	// Kept apart from an installed Spytify, though it stops at its flags.
	// A build that kept the fake player would record one session there,
	// and end.
	home := t.TempDir()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, release, "--once", "--fake", filepath.Join("..", "..", "testdata", "timelines", "basic.json"),
		"--set", "output.dir="+filepath.Join(home, "out"))
	cmd.Env = append(os.Environ(), "LOCALAPPDATA="+filepath.Join(home, "local"), "APPDATA="+filepath.Join(home, "roaming"),
		"XDG_STATE_HOME="+filepath.Join(home, "state"), "XDG_CONFIG_HOME="+filepath.Join(home, "config"),
		"SPYTIFY_CONFIG="+filepath.Join(home, "config.toml"), "SPYTIFY_SOCKET="+filepath.Join(home, "s.sock"))
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(out), "flag provided but not defined: -fake") {
		t.Errorf("the release build, with --fake: %v\n%s", err, out)
	}
}
