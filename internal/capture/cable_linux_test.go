//go:build integration && linux

package capture

import (
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/target"
)

func needPipeWire(t *testing.T) {
	t.Helper()
	if exec.Command("pw-cli", "info", "0").Run() != nil {
		t.Skip("no PipeWire session; source scripts/pipewire-session.sh first")
	}
}

func cableThere() bool { _, ok := pipewireNodeID(cableSink); return ok }

func within(d time.Duration, f func() bool) bool {
	for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if f() {
			return true
		}
	}
	return false
}

// The recording through the cable is the player's own samples, and closing
// the capture takes the cable away and leaves the player on its output.
func TestTheCableChangesNoSample(t *testing.T) {
	needPipeWire(t)
	src := noise()
	wav := filepath.Join(t.TempDir(), "noise.wav")
	writeNoise(t, wav, src)
	p, err := NewLinux(t.Logf)
	if err != nil {
		t.Fatal(err)
	}
	p.backend, p.ProtectOutput = pipewireTools{}, true
	if _, err := p.Open(t.Context(), target.Target{ProcessNames: []string{"pw-play"}}); err != nil {
		t.Fatal(err)
	}
	var got []byte
	var f pcm.Format
	read := make(chan struct{})
	go func() {
		defer close(read)
		for c := range p.Frames() {
			if c.Format != f {
				got, f = nil, c.Format
			}
			got = append(got, c.Data...)
		}
	}()
	if out, err := exec.Command("pw-play", wav).CombinedOutput(); err != nil {
		t.Fatalf("pw-play: %v %s", err, out)
	}
	p.Close()
	<-read
	if p.cable == nil {
		t.Fatal("the player was not sent to the cable")
	}
	r := compare(got, f, src)
	t.Logf("recorded at %d Hz: %.2f %% of samples on the 16-bit grid, %.2f %% of the frames found, %d offset change(s), %d overrun(s)",
		f.Rate, r.grid, r.found, r.offsets, p.Overruns())
	// PipeWire allowed to run at 48 kHz only converts the stream itself.
	if f.Rate == noiseFormat.Rate && (r.grid < 99.99 || r.found < 99.99) {
		t.Error("the recording is not the player's samples")
	}
	if !within(2*time.Second, func() bool { return !cableThere() }) {
		t.Error("the cable is still there after the session")
	}
}

// A cable that dies takes its output with it, and the stream plays on: what
// happens when spytifyd is killed, which ends pw-cli.
func TestTheCableEndsWithItsProgram(t *testing.T) {
	needPipeWire(t)
	c, err := openCable()
	if err != nil {
		t.Fatal(err)
	}
	wav := filepath.Join(t.TempDir(), "noise.wav")
	writeNoise(t, wav, noise())
	play := exec.Command("pw-play", wav)
	if err := play.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { play.Process.Kill(); play.Wait() })
	var n streamNode
	tg := target.Target{ProcessNames: []string{"pw-play"}}
	if !within(3*time.Second, func() bool { var ok bool; n, ok, _ = pipewireTools{}.find(tg); return ok }) {
		t.Fatal("pw-play has no stream")
	}
	if err := c.take(n.id); err != nil {
		t.Fatal(err)
	}
	if got := streamTarget(n.id); got != cableSink {
		t.Errorf("the stream's output is %q, want the cable", got)
	}
	time.Sleep(time.Second)
	if err := c.cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if !within(2*time.Second, func() bool { return !cableThere() }) {
		t.Fatal("the cable outlived its program")
	}
	if !within(3*time.Second, func() bool { m, ok, _ := pipewireTools{}.find(tg); return ok && m.key == n.key && m.running }) {
		t.Error("the player's stream stopped with the cable")
	}
	c.close()
}
