package encode

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
)

// On Windows, ffmpeg is looked for where winget, Chocolatey and Scoop put
// it, after the copy the zip ships beside spytifyd.
func TestWellKnownHasThePackageManagersPlaces(t *testing.T) {
	env := map[string]string{"LOCALAPPDATA": `C:\Users\u\AppData\Local`, "ProgramData": `C:\ProgramData`,
		"USERPROFILE": `C:\Users\u`, "ProgramFiles": `C:\Program Files`, "SystemDrive": `C:`}
	got := wellKnown("windows", func(k string) string { return env[k] })
	if len(got) < 5 {
		t.Fatalf("candidates %q", got)
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"WinGet", "chocolatey", "scoop", "Program Files", "ffmpeg.exe"} {
		if !strings.Contains(all, want) {
			t.Errorf("no %s candidate in %q", want, got)
		}
	}
	if mac := wellKnown("darwin", func(string) string { return "" }); !strings.Contains(strings.Join(mac, " "), "/opt/homebrew/bin/ffmpeg") {
		t.Errorf("macOS candidates %q", mac)
	}
	self, _ := os.Executable()
	if got := besideProgram("windows"); got != filepath.Join(filepath.Dir(self), "ffmpeg.exe") {
		t.Errorf("beside the program: %q", got)
	}
}

// The ffmpeg beside the program, the one the macOS app and the Windows zip
// ship, runs even when another ffmpeg comes first on PATH. SPYTIFY_FFMPEG
// still wins over both.
func TestTheFFmpegBesideTheProgramComesBeforePATH(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Skip(err)
	}
	// Both are the test binary, which says which it is (TestMain).
	t.Setenv("SPYTIFY_FAKE_FFMPEG", "version")
	name := "ffmpeg"
	if runtime.GOOS == "windows" {
		name = "ffmpeg.exe"
	}
	beside := filepath.Join(filepath.Dir(self), name)
	if _, err := os.Stat(beside); err == nil {
		t.Skipf("%s already exists", beside)
	}
	t.Cleanup(func() { os.Remove(beside) })
	copyFile(t, self, beside)
	onPath := t.TempDir()
	chosen := filepath.Join(onPath, name)
	copyFile(t, self, chosen)
	t.Setenv("PATH", onPath+string(os.PathListSeparator)+os.Getenv("PATH"))

	f, err := Find("ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != beside || f.Version != "ffmpeg version at "+beside {
		t.Errorf("found %s (%s), want the one beside the program, %s", f.Path, f.Version, beside)
	}
	if f, err := Find(chosen); err != nil || f.Path != chosen || f.Version != "ffmpeg version at "+chosen {
		t.Errorf("SPYTIFY_FFMPEG=%s found %+v, %v", chosen, f, err)
	}
}

// copyFile copies the program from to to, which it may run.
func copyFile(t *testing.T, from, to string) {
	t.Helper()
	data, err := os.ReadFile(from)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, data, 0o755); err != nil {
		t.Fatal(err)
	}
}

// The encoder list is read once, as core.info asks at every connection;
// a run that fails is not kept, and says why, with ffmpeg's last line.
func TestTheEncoderListIsReadOnce(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake ffmpeg is a shell script")
	}
	dir := t.TempDir()
	runs, fail := filepath.Join(dir, "runs"), filepath.Join(dir, "fail")
	script := filepath.Join(dir, "ffmpeg")
	body := `#!/bin/sh
echo run >> "` + runs + `"
[ -e "` + fail + `" ] && { printf 'ffmpeg version 7\nsomething broke\n\n' >&2; exit 1; }
printf 'Encoders:\n ------\n A....D libmp3lame           MP3\n A....D aac                  AAC\n'
`
	if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	count := func() int {
		b, _ := os.ReadFile(runs)
		return strings.Count(string(b), "run")
	}
	if err := os.WriteFile(fail, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f := &FFmpeg{Path: script}
	has, err := f.HasEncoder("libmp3lame")
	if has {
		t.Fatal("an encoder from a run that failed")
	}
	if err == nil || !strings.Contains(err.Error(), script+" -encoders: exit status 1: something broke") {
		t.Errorf("error %v, want the run, its exit and ffmpeg's last line", err)
	}
	if err := os.Remove(fail); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if !hasEncoder(t, f, "libmp3lame") || !hasEncoder(t, f, "aac") || hasEncoder(t, f, "libopus") {
			t.Fatal("the list is not what ffmpeg printed")
		}
	}
	if n := count(); n != 2 {
		t.Fatalf("ffmpeg ran %d times, want 2: the failed run, then one", n)
	}
}

// ffmpeg that Windows' application control refused to start, error 4551,
// is blocked, and still missing: session.start is refused. Another failure
// is only missing (#935).
func TestFFmpegApplicationControlRefusedIsBlocked(t *testing.T) {
	path := `C:\Spytify\ffmpeg.exe`
	refused := &os.PathError{Op: "fork/exec", Path: path, Err: syscall.Errno(4551)}
	err := probeFailed(path, refused)
	if !errors.Is(err, ErrBlocked) || !errors.Is(err, ErrMissing) {
		t.Errorf("%v: want blocked and missing", err)
	}
	if strings.Contains(err.Error(), "not found") {
		t.Errorf("%q says not found", err)
	}
	other := probeFailed(path, &os.PathError{Op: "fork/exec", Path: path, Err: syscall.Errno(2)})
	if errors.Is(other, ErrBlocked) || !errors.Is(other, ErrMissing) {
		t.Errorf("%v: want only missing", other)
	}
}

// ffmpeg that does not start, gone since it was found, says so when its
// encoders are asked for: whether the build has one is not known (#972).
// Refused by application control, it is blocked.
func TestAnFFmpegThatDoesNotStartSaysWhyItHasNoEncoder(t *testing.T) {
	gone := filepath.Join(t.TempDir(), "ffmpeg.exe")
	f := &FFmpeg{Path: gone}
	has, err := f.HasEncoder("libmp3lame")
	if has || err == nil || !strings.Contains(err.Error(), gone+" -encoders: ") {
		t.Errorf("HasEncoder = %v, %v; want false and why ffmpeg did not run", has, err)
	}
	if errors.Is(err, ErrBlocked) {
		t.Errorf("%v: a file that is gone is not blocked", err)
	}
	refused := &os.PathError{Op: "fork/exec", Path: gone, Err: syscall.Errno(4551)}
	if err := runFailed(gone, "-encoders", refused); !errors.Is(err, ErrBlocked) || errors.Is(err, ErrMissing) {
		t.Errorf("%v: want blocked, and not missing: ffmpeg was found", err)
	}
}
