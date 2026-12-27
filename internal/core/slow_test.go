package core

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// shortSlowAfter makes a step slow after d for this test.
func shortSlowAfter(t *testing.T, d time.Duration) {
	t.Helper()
	slowAfterInTests.Store(int64(d))
	t.Cleanup(func() { slowAfterInTests.Store(0) })
}

// logLines are the lines the logger got, in order.
func logLines(log *Logger) []string {
	var lines []string
	for _, ev := range log.Tail(0) {
		lines = append(lines, ev.Msg)
	}
	return lines
}

// indexOf is the first line of lines that holds s, -1 for none.
func indexOf(lines []string, s string) int {
	for i, l := range lines {
		if strings.Contains(l, s) {
			return i
		}
	}
	return -1
}

// A step that runs past slowAfter says so while it runs, then how long it
// took: a start that does not answer has named what it waits on by the
// time the window reports it. A quick one says nothing.
func TestASlowStepIsNamedInTheLog(t *testing.T) {
	shortSlowAfter(t, 20*time.Millisecond)
	log, _ := NewLogger("", nil)
	SlowStep(log, "quick", "doing something quick", func() {})
	var during []string
	SlowStep(log, "temp-sweep", "looking at the output folder", func() {
		deadline := time.Now().Add(5 * time.Second)
		for indexOf(logLines(log), "still in temp-sweep") < 0 && time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
		}
		during = logLines(log)
	})
	if i := indexOf(during, "still in temp-sweep after 20ms: looking at the output folder"); i < 0 {
		t.Fatalf("while it ran, the log was %q", during)
	}
	lines := logLines(log)
	still, took := indexOf(lines, "still in temp-sweep"), indexOf(lines, "temp-sweep took ")
	if still < 0 || took < still || !strings.HasSuffix(lines[took], ": looking at the output folder") {
		t.Errorf("log %q", lines)
	}
	if indexOf(lines, "quick") >= 0 {
		t.Errorf("a quick step logged: %q", lines)
	}
}

// slowVolume is the player's volume set through a mixer that answers once
// released, with err.
type slowVolume struct {
	meta.NowPlaying
	release chan struct{}
	err     error
}

func (s slowVolume) SetVolume(float64) error {
	<-s.release
	return s.err
}

// volumeBackends hands np out as the player.
type volumeBackends struct {
	fakeBackends
	np meta.NowPlaying
}

func (b volumeBackends) New(t target.Target) (capture.Capture, meta.NowPlaying, error) {
	c, _, err := b.fakeBackends.New(t)
	return c, b.np, err
}

// writeMarker leaves the marker of a session that raised the player's
// volume from 40% and stopped uncleanly.
func writeMarker(t *testing.T, c *Core) {
	t.Helper()
	if err := os.MkdirAll(c.env.StateDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(c.markerPath(), []byte(`{"volume":0.4}`), 0o600); err != nil {
		t.Fatal(err)
	}
}

// A start held by putting the player's volume back, which goes through the
// capture helper on Windows, names that step before it listens: the
// report of a start that did not answer says what it waited on.
func TestAStartHeldByTheVolumeRestoreSaysSo(t *testing.T) {
	shortSlowAfter(t, 20*time.Millisecond)
	c, _ := newTestCore(t, true)
	release := make(chan struct{})
	c.backends = volumeBackends{fakeBackends: c.backends.(fakeBackends), np: slowVolume{release: release}}
	writeMarker(t, c)
	done := make(chan struct{})
	go func() { c.Startup(); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for indexOf(logLines(c.log), "still in crash-recovery after") < 0 {
		if time.Now().After(deadline) {
			close(release)
			t.Fatalf("no line named the step: %q", logLines(c.log))
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the start did not go on once the volume was set")
	}
	lines := logLines(c.log)
	if indexOf(lines, "crash-recovery took ") < 0 || indexOf(lines, "restored the player volume to 40%") < 0 {
		t.Errorf("log %q", lines)
	}
}

// A volume that cannot be put back says why, and its marker stays for the
// next start: until now nothing said a start had tried.
func TestAVolumeThatCannotBeRestoredSaysWhy(t *testing.T) {
	c, _ := newTestCore(t, true)
	release := make(chan struct{})
	close(release)
	c.backends = volumeBackends{fakeBackends: c.backends.(fakeBackends), np: slowVolume{release: release, err: errors.New("the player has no audio session yet")}}
	writeMarker(t, c)
	c.Startup()
	lines := logLines(c.log)
	if indexOf(lines, "could not restore the player volume to 40% after an unclean stop: the player has no audio session yet") < 0 {
		t.Errorf("log %q", lines)
	}
	if _, err := os.Stat(c.markerPath()); err != nil {
		t.Error("the marker went though the volume was not restored")
	}
}

// core.info names the check it is still in: the window waits for its
// answer before it says the recorder answers.
func TestASlowCheckOfCoreInfoIsNamed(t *testing.T) {
	c, _ := newTestCore(t, true)
	shortSlowAfter(t, 20*time.Millisecond)
	release := make(chan struct{})
	c.backends = probeBackends{fakeBackends: c.backends.(fakeBackends), release: release}
	done := make(chan struct{})
	go func() { c.Info(); close(done) }()
	deadline := time.Now().Add(5 * time.Second)
	for indexOf(logLines(c.log), "still in backend-probe after") < 0 {
		if time.Now().After(deadline) {
			close(release)
			t.Fatalf("no line named the check: %q", logLines(c.log))
		}
		time.Sleep(5 * time.Millisecond)
	}
	close(release)
	<-done
	if indexOf(logLines(c.log), "backend-probe took ") < 0 {
		t.Errorf("log %q", logLines(c.log))
	}
}

// probeBackends' Probe answers once released.
type probeBackends struct {
	fakeBackends
	release chan struct{}
}

func (b probeBackends) Probe(t target.Target) []proto.Check {
	<-b.release
	return b.fakeBackends.Probe(t)
}
