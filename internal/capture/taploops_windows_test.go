package capture

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// spytify-tap.exe's two loops take part of their code from files that
// main.cpp includes where the lines were, so the helper builds from the
// same code (windows/spytify-tap): what wakes the follower and how often
// it reads with no word from Windows (wake.h, #911), what it says of a
// read and what it reads next (follow.inc, #911 and the volume line of
// #907), how much audio the engine holds and how often the capture loop
// wakes with no packet (engine.h, #884 and #883), and what the packets of
// each 2 s brought, those that followed dropped audio included (hear.inc
// and tick.inc, #884). loops_test.cpp includes them in loops of its own,
// with the Windows headers, so it builds with this computer's MinGW-w64
// C++ compiler and the warnings of scripts/build-windows.sh.
func TestWindowsTapLoops(t *testing.T) {
	cxx := ""
	for _, c := range []string{os.Getenv("CXX"), "c++", "g++", "clang++"} {
		if c == "" {
			continue
		}
		if _, err := exec.LookPath(c); err == nil {
			cxx = c
			break
		}
	}
	if cxx == "" {
		t.Skip("no C++ compiler (c++, g++ or clang++)")
	}
	src := filepath.Join("..", "..", "windows", "spytify-tap", "loops_test.cpp")
	dir := t.TempDir()
	prog := filepath.Join(dir, "loops_test.exe")
	b, err := exec.Command(cxx, "-O2", "-Wall", "-Wextra", "-std=c++17", "-static", "-o", prog, src, "-lole32", "-luuid").CombinedOutput()
	if err != nil {
		t.Fatalf("%s: %v\n%s", cxx, err, b)
	}
	if len(b) > 0 {
		t.Logf("%s:\n%s", cxx, b)
	}

	out, err := exec.Command(prog, filepath.Join(dir, "stderr.txt")).Output()
	cases := 0
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		status, rest, _ := strings.Cut(strings.TrimSuffix(line, "\r"), " ")
		name, why, _ := strings.Cut(rest, ": ")
		switch status {
		case "ok":
			cases++
			t.Run(name, func(t *testing.T) {})
		case "FAIL":
			cases++
			t.Run(name, func(t *testing.T) { t.Error(why) })
		}
	}
	if cases == 0 || (err != nil && !t.Failed()) {
		t.Fatalf("loops_test: %v\n%s", err, out)
	}
}
