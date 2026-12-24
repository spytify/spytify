package capture

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// While the player plays to a virtual cable, spytify-tap.exe plays what it
// records to the speakers (windows/spytify-tap/speaker.h). Keeping the two
// clocks together is plain C++ (forward.h), so it builds and runs with this
// computer's compiler: half an hour at 300 ppm apart must keep its delay and
// have no click.
func TestWindowsTapForwardsToTheSpeakers(t *testing.T) {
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
	prog := filepath.Join(t.TempDir(), "forward_test")
	if runtime.GOOS == "windows" {
		prog += ".exe"
	}
	src := filepath.Join("..", "..", "windows", "spytify-tap", "forward_test.cpp")
	if b, err := exec.Command(cxx, "-O2", "-Wall", "-Wextra", "-std=c++17", "-D_USE_MATH_DEFINES", "-o", prog, src).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", cxx, err, b)
	}
	out, err := exec.Command(prog).Output()
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if why, bad := strings.CutPrefix(strings.TrimSpace(line), "FAIL "); bad {
			t.Error(why)
		}
	}
	if err != nil && !t.Failed() {
		t.Fatalf("forward_test: %v\n%s", err, out)
	}
}
