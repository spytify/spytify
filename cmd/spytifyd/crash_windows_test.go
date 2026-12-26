//go:build windows && !release

package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/crash"
)

// dieRunning has the child of the test below run as spytifyd, then, once
// it answers on its socket, die as it did in #968.
const dieRunning = "SPYTIFYD_TEST_DIE_RUNNING"

func init() {
	if os.Getenv(dieRunning) == "" {
		return
	}
	go func() {
		for i := 0; i < 1000; i++ {
			if _, err := os.Stat(os.Getenv("SPYTIFY_SOCKET")); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		badPointer()
		os.Stderr.WriteString("the runtime let the bad pointer be\n")
		os.Exit(3)
	}()
	os.Exit(run())
}

// one is the value await left in a pointer in #968.
var one uintptr = 1

// badPointer leaves 0x1 in a pointer of its frame, as await did in #968,
// then grows its stack: moving the frame, the runtime gives up.
//
//go:noinline
func badPointer() {
	p := *(*unsafe.Pointer)(unsafe.Pointer(&one))
	deep(1 << 10)
	runtime.KeepAlive(p)
}

//go:noinline
func deep(n int) byte {
	var b [512]byte
	b[n%len(b)] = byte(n)
	if n > 0 {
		b[0] = deep(n - 1)
	}
	return b[0]
}

// Started by the app, detached and with a pipe for stderr that the app
// stops reading once the recorder answers, spytifyd keeps what the runtime
// prints before its trace when it dies of a fatal error: the error, and
// the line that names the bad pointer and its frame (#968, SPYTIFY-10).
// Its log still goes to the pipe. The recorder plays --fake, which a build
// with -tags release leaves out.
func TestAFatalErrorKeepsItsMessage(t *testing.T) {
	dir := t.TempDir()
	config := filepath.Join(dir, "config.toml")
	cmd := exec.Command(os.Args[0], "--fake", filepath.Join("..", "..", "testdata", "timelines", "basic.json"), "--set", "output.dir="+filepath.Join(dir, "out"))
	cmd.Env = append(os.Environ(), dieRunning+"=1",
		"LOCALAPPDATA="+filepath.Join(dir, "local"), "APPDATA="+filepath.Join(dir, "roaming"),
		"SPYTIFY_CONFIG="+config, "SPYTIFY_SOCKET="+filepath.Join(dir, "s.sock"))
	// As internal/ui/link starts it.
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS | windows.CREATE_NO_WINDOW}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err == nil {
		t.Fatalf("the recorder did not die:\n%s", stderr.String())
	}

	path := filepath.Join(dir, "local", "Spytify", "spytifyd.crash.log")
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	trace := crash.WithLost(path, string(b))
	if got := crash.Headline(trace); got != "fatal error: invalid pointer found on stack" {
		t.Errorf("headline %q", got)
	}
	header := crash.Header(trace)
	if len(header) != 2 || !strings.HasPrefix(header[0], "runtime: bad pointer in frame github.com/spytify/spytify/cmd/spytifyd.badPointer at 0x") || !strings.HasSuffix(header[0], ": 0x1") {
		t.Errorf("header %q, trace:\n%.400s", header, trace)
	}
	if !strings.Contains(stderr.String(), "config "+config) {
		t.Errorf("the log did not reach stderr:\n%s", stderr.String())
	}
}
