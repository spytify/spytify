package encode

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"unicode/utf8"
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

// Characterization: every place wellKnown gives, in order, for each
// system. A variable that is not set gives none.
func TestWellKnownPlaces(t *testing.T) {
	sep := string(filepath.Separator)
	root := t.TempDir()
	gyan := filepath.Join(root, "Microsoft", "WinGet", "Packages", "Gyan.FFmpeg_Microsoft.Winget.Source_8wekyb3d8bbwe", "ffmpeg-7.1-full_build", "bin", "ffmpeg.exe")
	if err := os.MkdirAll(filepath.Dir(gyan), 0o755); err != nil {
		t.Fatal(err)
	}
	// Never run: only its name is looked for.
	if err := os.WriteFile(gyan, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	env := map[string]string{"LOCALAPPDATA": root, "ProgramData": sep + "PD", "USERPROFILE": sep + "U", "ProgramFiles": sep + "PF", "SystemDrive": sep + "S"}
	unix := []string{"/opt/homebrew/bin/ffmpeg", "/usr/local/bin/ffmpeg", "/usr/bin/ffmpeg", "/snap/bin/ffmpeg"}
	for _, c := range []struct {
		goos string
		env  map[string]string
		want []string
	}{
		{"windows", env, []string{
			filepath.Join(root, "Microsoft", "WinGet", "Links", "ffmpeg.exe"),
			gyan,
			filepath.FromSlash("/PD/chocolatey/bin/ffmpeg.exe"),
			filepath.FromSlash("/U/scoop/shims/ffmpeg.exe"),
			filepath.FromSlash("/PF/ffmpeg/bin/ffmpeg.exe"),
			filepath.FromSlash("/S/ffmpeg/bin/ffmpeg.exe"),
		}},
		{"windows", map[string]string{"USERPROFILE": sep + "U"}, []string{filepath.FromSlash("/U/scoop/shims/ffmpeg.exe")}},
		{"windows", nil, nil},
		{"darwin", env, unix},
		{"linux", nil, unix},
	} {
		got := wellKnown(c.goos, func(k string) string { return c.env[k] })
		if strings.Join(got, "\n") != strings.Join(c.want, "\n") {
			t.Errorf("%s with %v:\n%s\nwant\n%s", c.goos, c.env, strings.Join(got, "\n"), strings.Join(c.want, "\n"))
		}
	}
}

// Characterization: the copy beside the program is named for the system.
func TestBesideProgram(t *testing.T) {
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for goos, name := range map[string]string{"windows": "ffmpeg.exe", "darwin": "ffmpeg", "linux": "ffmpeg", "": "ffmpeg"} {
		if got := besideProgram(goos); got != filepath.Join(filepath.Dir(self), name) {
			t.Errorf("%q: %s, want %s beside %s", goos, got, name, self)
		}
	}
}

// Characterization: "ffmpeg" is looked for beside the program, then on
// PATH, then in each well-known place in turn; another name only on PATH.
// Each file is empty, and never run.
func TestLocateLooksInThisOrder(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("outside Windows, the well-known places are the system's own folders")
	}
	if _, err := os.Stat(besideProgram(runtime.GOOS)); err == nil {
		t.Skip("an ffmpeg is beside the test binary")
	}
	root := t.TempDir()
	for _, env := range []string{"LOCALAPPDATA", "ProgramData", "USERPROFILE", "ProgramFiles", "SystemDrive"} {
		t.Setenv(env, filepath.Join(root, env))
	}
	onPath := filepath.Join(root, "PATH")
	t.Setenv("PATH", onPath)
	if p, err := locate("ffmpeg"); p != "" || err != exec.ErrNotFound {
		t.Fatalf("nothing anywhere: %q, %v; want exec.ErrNotFound", p, err)
	}
	// From the last place to the first: each comes before those after it.
	for _, p := range []string{
		filepath.Join(root, "SystemDrive", "ffmpeg", "bin", "ffmpeg.exe"),
		filepath.Join(root, "ProgramFiles", "ffmpeg", "bin", "ffmpeg.exe"),
		filepath.Join(root, "USERPROFILE", "scoop", "shims", "ffmpeg.exe"),
		filepath.Join(root, "ProgramData", "chocolatey", "bin", "ffmpeg.exe"),
		filepath.Join(root, "LOCALAPPDATA", "Microsoft", "WinGet", "Packages", "Gyan.FFmpeg.Essentials_x", "ffmpeg-7.1-essentials_build", "bin", "ffmpeg.exe"),
		filepath.Join(root, "LOCALAPPDATA", "Microsoft", "WinGet", "Links", "ffmpeg.exe"),
		filepath.Join(onPath, "ffmpeg.exe"),
	} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, nil, 0o644); err != nil {
			t.Fatal(err)
		}
		if got, err := locate("ffmpeg"); got != p || err != nil {
			t.Errorf("found %q, %v; want %s", got, err, p)
		}
	}
	// Another name is looked for on PATH alone.
	if err := os.Remove(filepath.Join(onPath, "ffmpeg.exe")); err != nil {
		t.Fatal(err)
	}
	if p, err := locate("ffmpeg.exe"); p != "" || err == nil {
		t.Errorf("ffmpeg.exe found at %q, %v; want only PATH looked at", p, err)
	}
}

// Characterization: Find reads the first line of what ffmpeg -version
// says; an ffmpeg it cannot find or run is missing.
func TestFindReadsTheVersionsFirstLine(t *testing.T) {
	ff, runs := scripted(t, "", "")
	f, err := Find(ff.Path)
	if err != nil {
		t.Fatal(err)
	}
	if f.Path != ff.Path || f.Version != "ffmpeg version 9.9-fake Copyright (c) the fake" {
		t.Errorf("found %s, version %q", f.Path, f.Version)
	}
	if r := runs(); len(r) != 1 || strings.Join(r[0].Args, " ") != "-hide_banner -version" {
		t.Errorf("runs %+v, want one -hide_banner -version", r)
	}

	t.Setenv("SPYTIFY_FAKE_FAIL", "version")
	f, err = Find(ff.Path)
	if f != nil || !errors.Is(err, ErrMissing) || errors.Is(err, ErrBlocked) {
		t.Errorf("an ffmpeg that fails: %v, %v; want missing only", f, err)
	}
	// ffmpeg's last line is kept, as in HasEncoder's error (#1105).
	if want := "ffmpeg not found; install it or set SPYTIFY_FFMPEG: " + ff.Path + " -version: exit status 1: fake failure"; err == nil || err.Error() != want {
		t.Errorf("error %v, want %q", err, want)
	}

	f, err = Find("spytify-no-such-ffmpeg")
	if want := "ffmpeg not found; install it or set SPYTIFY_FFMPEG (spytify-no-such-ffmpeg)"; f != nil || !errors.Is(err, ErrMissing) || err.Error() != want {
		t.Errorf("a name found nowhere: %v, %v; want %q", f, err, want)
	}
}

// Characterization: the encoders are the second word of each line of
// ffmpeg -encoders that has two, read once; a run that fails is tried
// again, and says why with ffmpeg's last line.
func TestHasEncoderReadsTheSecondWords(t *testing.T) {
	ff, runs := scripted(t, "", "encoders")
	has, err := ff.HasEncoder("aac")
	if want := ff.Path + " -encoders: exit status 1: fake failure"; has || err == nil || err.Error() != want {
		t.Errorf("HasEncoder = %v, %v; want false and %q", has, err, want)
	}
	t.Setenv("SPYTIFY_FAKE_FAIL", "")
	for name, want := range map[string]bool{
		"libmp3lame": true,
		"aac":        true,
		// today: the legend's "=" reads as an encoder.
		"=":         true,
		"libopus":   false,
		"MP3":       false,
		"Encoders:": false,
		"------":    false,
		"":          false,
	} {
		if got := hasEncoder(t, ff, name); got != want {
			t.Errorf("HasEncoder(%q) = %v, want %v", name, got, want)
		}
	}
	r := runs()
	if len(r) != 2 || strings.Join(r[1].Args, " ") != "-hide_banner -encoders" {
		t.Errorf("runs %+v, want the failed one, then one -hide_banner -encoders", r)
	}
}

// Characterization: why a run of path failed.
func TestRunFailed(t *testing.T) {
	path := filepath.Join("C:", "Spytify", "ffmpeg.exe")
	exit := func(stderr string) error { return &exec.ExitError{Stderr: []byte(stderr)} }
	for _, c := range []struct {
		name string
		err  error
		want string
	}{
		{"an exit with ffmpeg's words", exit("ffmpeg version 7\nsomething broke\n\n"), path + " -encoders: <nil>: something broke"},
		{"an exit with CRLF", exit("first\r\nlast\r\n"), path + " -encoders: <nil>: last"},
		{"an exit with blank words", exit(" \n\n"), path + " -encoders: <nil>"},
		{"an exit with none", exit(""), path + " -encoders: <nil>"},
		{"a wrapped exit", fmt.Errorf("waiting: %w", exit("why")), path + " -encoders: waiting: <nil>: why"},
		{"another error", errors.New("boom"), path + " -encoders: boom"},
	} {
		err := runFailed(path, "-encoders", c.err)
		if err.Error() != c.want || !errors.Is(err, c.err) || errors.Is(err, ErrBlocked) || errors.Is(err, ErrMissing) {
			t.Errorf("%s: %q, want %q, wrapping its cause", c.name, err, c.want)
		}
	}
	refused := &os.PathError{Op: "fork/exec", Path: path, Err: syscall.Errno(4551)}
	err := runFailed(path, "-encoders", refused)
	if want := "ffmpeg blocked by Windows' application control: " + path + " -encoders: " + refused.Error(); err.Error() != want || !errors.Is(err, refused) {
		t.Errorf("%q, want %q", err, want)
	}
}

// Characterization: the last line of what ffmpeg wrote, at most 200
// bytes, cut between characters (#1104).
func TestLastLine(t *testing.T) {
	accents := "a" + strings.Repeat("é", 150)
	for _, c := range []struct {
		name string
		in   []byte
		want string
	}{
		{"nothing", nil, ""},
		{"blank", []byte(" \n\n"), ""},
		{"one line", []byte("one"), "one"},
		{"blank lines after", []byte("a\nb\n\n"), "b"},
		{"CRLF", []byte("a\r\nb\r\n"), "b"},
		{"spaces", []byte("a\n  b  \n"), "b"},
		{"200 bytes", []byte(strings.Repeat("x", 200)), strings.Repeat("x", 200)},
		{"201 bytes", []byte(strings.Repeat("x", 201)), strings.Repeat("x", 200)},
		{"a character cut at 200 bytes", []byte(accents), accents[:199]},
	} {
		if got := lastLine(c.in); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	if utf8.ValidString(accents[:200]) {
		t.Error("200 bytes cut no character: the case shows nothing")
	}
	if !utf8.ValidString(lastLine([]byte(accents))) {
		t.Error("lastLine cut a character")
	}
}
