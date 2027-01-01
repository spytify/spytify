package encode

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/spytify/spytify/internal/proc"
)

// FFmpeg is a located ffmpeg binary.
type FFmpeg struct {
	Path    string
	Version string
	// StallAfter, when set, is how long a run may go without moving
	// through the audio before it is stopped; zero is stallAfter. Only
	// tests set it, to see a stall in seconds.
	StallAfter time.Duration

	// encoders is the build's encoder list once read: core.info asks at
	// every connection, and the list never changes (#845).
	mu       sync.Mutex
	encoders map[string]bool
}

// ErrMissing means ffmpeg could not be run; session.start is refused.
var ErrMissing = errors.New("ffmpeg not found; install it or set SPYTIFY_FFMPEG")

// ErrBlocked means Windows' application control, Smart App Control or a
// policy set by whoever manages the computer, refused to run ffmpeg: the
// file is there. Find's error is then ErrMissing as well.
var ErrBlocked = errors.New("ffmpeg blocked by Windows' application control")

// errPolicyBlocked is Windows' ERROR_SYSTEM_INTEGRITY_POLICY_VIOLATION,
// what starting a program that application control refuses returns (#935).
// The number, not x/sys/windows' name, so that the check builds everywhere.
const errPolicyBlocked = syscall.Errno(4551)

// alsoMissing is an error that is ErrMissing too, with its own words.
type alsoMissing struct{ error }

func (e alsoMissing) Unwrap() error { return e.error }

func (alsoMissing) Is(target error) bool { return target == ErrMissing }

// probeFailed is Find's error when running path -version failed: ErrMissing,
// and ErrBlocked when application control refused to start it. It keeps
// the last line ffmpeg wrote to stderr, as runFailed does (#1105): a
// missing library, say, that the loader names before the exit.
func probeFailed(path string, err error) error {
	err = runFailed(path, "-version", err)
	if errors.Is(err, ErrBlocked) {
		return alsoMissing{err}
	}
	return fmt.Errorf("%w: %v", ErrMissing, err)
}

// besideProgram is the copy the macOS app and the Windows zip ship, in
// the folder of spytifyd and the app.
func besideProgram(goos string) string {
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	if goos == "windows" {
		return filepath.Join(filepath.Dir(self), "ffmpeg.exe")
	}
	return filepath.Join(filepath.Dir(self), "ffmpeg")
}

// wellKnown are tried when ffmpeg is neither beside the program nor on
// PATH, as for an app started from a desktop launcher with a minimal PATH,
// or on Windows, where PATH rarely has it: where package managers and
// people put it.
func wellKnown(goos string, getenv func(string) string) []string {
	if goos != "windows" {
		return []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg", "/snap/bin/ffmpeg"}
	}
	var c []string
	exe := "ffmpeg.exe"
	join := func(env string, parts ...string) {
		if base := getenv(env); base != "" {
			c = append(c, filepath.Join(append([]string{base}, parts...)...))
		}
	}
	join("LOCALAPPDATA", "Microsoft", "WinGet", "Links", exe)
	if base := getenv("LOCALAPPDATA"); base != "" {
		// winget's Gyan.FFmpeg packages, whose link PATH only sees after a
		// new sign-in.
		found, _ := filepath.Glob(filepath.Join(base, "Microsoft", "WinGet", "Packages", "Gyan.FFmpeg*", "*", "bin", exe))
		c = append(c, found...)
	}
	join("ProgramData", "chocolatey", "bin", exe)
	join("USERPROFILE", "scoop", "shims", exe)
	join("ProgramFiles", "ffmpeg", "bin", exe)
	join("SystemDrive", string(filepath.Separator)+"ffmpeg", "bin", exe)
	return c
}

// Find resolves name and reads its version. A name other than "ffmpeg",
// from SPYTIFY_FFMPEG, is taken as given: a path, or a command on PATH.
// "ffmpeg" is the copy beside the program first, so a program of that
// name earlier on PATH cannot stand in for it, then PATH, then wellKnown.
func Find(name string) (*FFmpeg, error) {
	path, err := locate(name)
	if err != nil {
		return nil, fmt.Errorf("%w (%s)", ErrMissing, name)
	}
	probe := proc.Command(path, "-hide_banner", "-version")
	out, err := probe.Output()
	if err != nil {
		return nil, probeFailed(path, err)
	}
	version := strings.SplitN(string(out), "\n", 2)[0]
	return &FFmpeg{Path: path, Version: strings.TrimSpace(version)}, nil
}

func locate(name string) (string, error) {
	if name != "ffmpeg" {
		return exec.LookPath(name)
	}
	if p := besideProgram(runtime.GOOS); p != "" {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p, nil
	}
	for _, p := range wellKnown(runtime.GOOS, os.Getenv) {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", exec.ErrNotFound
}

// HasEncoder reports whether this ffmpeg build has an encoder. The list is
// read once; a run that fails is tried again at the next call. An error
// says that ffmpeg did not run, and why: whether the build has the encoder
// is then not known (#972). It is ErrBlocked when Windows' application
// control refused to start it.
func (f *FFmpeg) HasEncoder(name string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.encoders == nil {
		out, err := proc.Command(f.Path, "-hide_banner", "-encoders").Output()
		if err != nil {
			return false, runFailed(f.Path, "-encoders", err)
		}
		f.encoders = map[string]bool{}
		for _, line := range strings.Split(string(out), "\n") {
			if fields := strings.Fields(line); len(fields) >= 2 {
				f.encoders[fields[1]] = true
			}
		}
	}
	return f.encoders[name], nil
}

// runFailed is why running path with arg failed: the error, then the last
// line ffmpeg wrote to stderr, if it wrote one; ErrBlocked as well when
// application control refused to start it.
func runFailed(path, arg string, err error) error {
	if errors.Is(err, errPolicyBlocked) {
		return fmt.Errorf("%w: %s %s: %w", ErrBlocked, path, arg, err)
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if line := lastLine(exit.Stderr); line != "" {
			return fmt.Errorf("%s %s: %w: %s", path, arg, err, line)
		}
	}
	return fmt.Errorf("%s %s: %w", path, arg, err)
}

// lastLine is the last line of out that is not blank, at most 200 bytes,
// cut between characters, as head does (#1104).
func lastLine(out []byte) string {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	line := strings.TrimSpace(lines[len(lines)-1])
	if len(line) > 200 {
		line = strings.ToValidUTF8(line[:200], "")
	}
	return line
}
