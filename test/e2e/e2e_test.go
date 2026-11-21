// Package e2e builds spytifyd and spytify-cli and drives them as a user
// would, with the fake player standing in for a real one.
package e2e

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/internal/ui/link"
	"github.com/spytify/spytify/internal/ui/model"
)

var bin string

// exe is the path of a command built by TestMain.
func exe(name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(bin, name)
}

func TestMain(m *testing.M) {
	if os.Getenv("SPYTIFY_E2E_APP") != "" {
		// Stand in for the app: start the recorder its way, then quit,
		// letting it outlive the app as a Quit does while it saves.
		l := link.New(os.Getenv("SPYTIFY_SOCKET"), model.New())
		if err := l.StartDaemon(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := l.Release(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		os.Exit(0)
	}
	dir, err := os.MkdirTemp("", "spy-bin")
	if err != nil {
		panic(err)
	}
	bin = dir
	for _, cmd := range []string{"spytifyd", "spytify-cli"} {
		out, err := exec.Command("go", "build", "-o", exe(cmd), "../../cmd/"+cmd).CombinedOutput()
		if err != nil {
			panic(string(out))
		}
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

type env struct {
	t      *testing.T
	dir    string
	out    string
	socket string
	vars   []string
}

func newEnv(t *testing.T) *env {
	t.Helper()
	testkit.Need(t, "ffmpeg", exec.LookPath)
	dir, err := os.MkdirTemp("", "spy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	e := &env{t: t, dir: dir, out: filepath.Join(dir, "out"), socket: filepath.Join(dir, "s.sock")}
	e.vars = append(os.Environ(),
		"SPYTIFY_TARGET_PROCESS=fakeplayer",
		"SPYTIFY_SOCKET="+e.socket,
		"SPYTIFY_CONFIG="+filepath.Join(dir, "config.toml"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"),
		"HOME="+dir,
		// Windows keeps the state and the user .env here instead.
		"LOCALAPPDATA="+filepath.Join(dir, "local"),
		"APPDATA="+filepath.Join(dir, "roaming"),
	)
	return e
}

var quiet = []string{
	"--set", "encode.format=wav", "--set", "recorder.normalize=false",
	"--set", "output.group_by=none", "--set", "tags.cover=false",
}

func (e *env) daemonArgs(timeline string, extra ...string) []string {
	args := []string{"--fake", filepath.Join("..", "..", "testdata", "timelines", timeline+".json"), "--set", "output.dir=" + e.out}
	return append(append(args, quiet...), extra...)
}

func (e *env) cli(args ...string) (string, error) {
	cmd := exec.Command(exe("spytify-cli"), args...)
	cmd.Env = e.vars
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (e *env) mustCLI(args ...string) string {
	e.t.Helper()
	out, err := e.cli(args...)
	if err != nil {
		e.t.Fatalf("spytify-cli %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestDaemonAndCLI(t *testing.T) {
	e := newEnv(t)
	logs := &bytes.Buffer{}
	d := exec.Command(exe("spytifyd"), e.daemonArgs("basic")...)
	d.Env, d.Stdout, d.Stderr = e.vars, logs, logs
	if err := d.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan error, 1)
	gone := make(chan struct{})
	go func() { exited <- d.Wait(); close(gone) }()
	defer func() {
		select {
		case <-gone:
		default:
			d.Process.Kill()
			<-gone
		}
	}()
	deadline := time.Now().Add(10 * time.Second)
	for {
		if _, err := os.Stat(e.socket); err == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("daemon did not listen; log:\n%s", logs)
		}
		time.Sleep(50 * time.Millisecond)
	}

	if out := e.mustCLI("info"); !strings.Contains(out, "target   process=fakeplayer") || !strings.Contains(out, "[ok  ] fake player") {
		t.Fatalf("info:\n%s", out)
	}
	if out := e.mustCLI("set", "recorder.boundary_window_ms=400", "output.prefix=counter"); !strings.Contains(out, "set output.prefix") {
		t.Fatalf("set:\n%s", out)
	}
	if out, err := e.cli("set", "encode.format=ogg"); err == nil || !strings.Contains(out, "rejected encode.format: expected one of mp3, aac, flac, wav") {
		t.Fatalf("invalid set accepted:\n%s", out)
	}
	if out := e.mustCLI("get", "output.prefix", "recorder.boundary_window_ms"); out != "output.prefix = counter\nrecorder.boundary_window_ms = 400\n" {
		t.Fatalf("get:\n%q", out)
	}
	cfg, err := os.ReadFile(filepath.Join(e.dir, "config.toml"))
	if err != nil || !strings.Contains(string(cfg), `prefix = "counter"`) {
		t.Fatalf("config.toml not written: %v\n%s", err, cfg)
	}

	if out := e.mustCLI("start"); !strings.Contains(out, "started") {
		t.Fatalf("start:\n%s", out)
	}
	for deadline := time.Now().Add(60 * time.Second); ; {
		out := e.mustCLI("status")
		if strings.Contains(out, "state    idle") {
			if !strings.Contains(out, "counters") {
				t.Fatalf("status:\n%s", out)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("session did not end:\n%s\nlog:\n%s", out, logs)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// The session ends with the capture: its last takes go on to their
	// files after it.
	want := []string{"001 Neon Harbor - Midnight Ferry.wav", "002 Juno Vale - Paper Lanterns.wav", "003 Marlow Keys - Golden Hour - 2011 Remaster.wav"}
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
		out := e.mustCLI("tail", "-n", "200")
		if strings.Contains(out, "saved "+filepath.Join(e.out, want[2])) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("tail:\n%s", out)
		}
	}
	if files := fake.AudioFiles(e.out); strings.Join(files, "|") != strings.Join(want, "|") {
		t.Fatalf("files = %v, want %v\nlog:\n%s", files, want, logs)
	}
	if out := e.mustCLI("--json", "status"); !strings.Contains(out, `"state":"idle"`) {
		t.Fatalf("json status: %s", out)
	}
	if out, err := e.cli("stop"); err == nil || !strings.Contains(out, "no session is running") {
		t.Fatalf("stop without session:\n%s", out)
	}

	e.mustCLI("shutdown")
	select {
	case err := <-exited:
		if err != nil {
			t.Fatalf("daemon exit: %v\n%s", err, logs)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("daemon did not exit after shutdown")
	}
	if _, err := os.Stat(e.socket); !os.IsNotExist(err) {
		t.Fatal("socket left behind")
	}
}

// The recorder plays a timeline as the scenarios do, its actions included:
// control's skip at 10 s leaves its first track incomplete.
func TestOnceWritesEventsForTheVerifier(t *testing.T) {
	for _, name := range []string{"jitter", "ads", "control"} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			events := filepath.Join(e.dir, "events.jsonl")
			d := exec.Command(exe("spytifyd"), e.daemonArgs(name, "--once", "--events", events)...)
			d.Env = e.vars
			if out, err := d.CombinedOutput(); err != nil {
				t.Fatalf("spytifyd --once: %v\n%s", err, out)
			}
			tl, err := fake.Load(filepath.Join("..", "..", "testdata", "timelines", name+".json"))
			if err != nil {
				t.Fatal(err)
			}
			if problems := fake.Verify(tl, tl.Expect, -1, e.out, testkit.ReadEvents(t, events)); len(problems) > 0 {
				t.Fatal(strings.Join(problems, "\n"))
			}
		})
	}
}

func TestDaemonRefusesWithoutTarget(t *testing.T) {
	e := newEnv(t)
	d := exec.Command(exe("spytifyd"))
	d.Env = append(e.vars, "SPYTIFY_TARGET_PROCESS=")
	out, err := d.CombinedOutput()
	if ee, ok := err.(*exec.ExitError); !ok || ee.ExitCode() != 2 || !strings.Contains(string(out), "SPYTIFY_TARGET_PROCESS is not set") {
		t.Fatalf("exit %v:\n%s", err, out)
	}
}

// A recorder the app let outlive it (a Quit, while the last takes are
// saved) keeps running. The recorder's error output was a pipe to the app:
// once the app was gone, the recorder's next log line killed it (SIGPIPE).
// An app killed or crashed takes its recorder with it on Windows: see
// internal/ui/link's job tests.
func TestTheRecorderOutlivesTheAppThatStartedIt(t *testing.T) {
	e := newEnv(t)
	launch := "true"
	if runtime.GOOS == "windows" {
		launch = "rem"
	}
	e.vars = append(e.vars, "SPYTIFY_TARGET_LAUNCH="+launch, "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	app := exec.Command(os.Args[0], "-test.run=^$")
	app.Env = append(e.vars, "SPYTIFY_E2E_APP=1")
	if out, err := app.CombinedOutput(); err != nil {
		t.Fatalf("the app could not start the recorder: %v\n%s", err, out)
	}
	t.Cleanup(func() { e.cli("shutdown") })
	if _, err := e.cli("info"); err != nil {
		t.Fatalf("the recorder is not up: %v", err)
	}
	// The recorder logs "starting the player" now that the app is gone.
	e.cli("launch")
	time.Sleep(500 * time.Millisecond)
	if out, err := e.cli("info"); err != nil {
		t.Fatalf("the recorder died after the app quit: %v\n%s", err, out)
	}
}
