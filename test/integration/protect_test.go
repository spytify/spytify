//go:build integration && linux

package integration

import (
	"bytes"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"syscall"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/fake"
)

const (
	cable    = "spytify-cable"
	cableOut = "spytify-cable-output"
)

// Every timeline is recorded as well through the virtual output as without
// it: pauses, skips, seeks, ads, gapless tracks and a new sample rate.
func TestProtectedPlayerIsRecordedAsWithout(t *testing.T) {
	requireSession(t)
	for _, name := range timelines(t) {
		t.Run(name, func(t *testing.T) { protected(t, name) })
	}
	if nodeNamed(t, cable) {
		t.Error("the virtual output is still there after the sessions")
	}
}

// A headset that disconnects in the middle of a track stops nothing: every
// track is saved, and the player is heard on the next output. PipeWire may
// drop a cycle or two as it leaves, so that one track may lack up to 50 ms.
func TestProtectedPlayerOutlivesItsHeadset(t *testing.T) {
	requireSession(t)
	const headset = "spytify-test-headset"
	props := "{ factory.name=support.null-audio-sink node.name=" + headset + " media.class=Audio/Sink object.linger=true audio.position=[ FL FR ] priority.session=3000 }"
	if out, err := exec.Command("pw-cli", "create-node", "adapter", props).CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, out)
	}
	remove := func() { exec.Command("pw-cli", "destroy", headset).Run() }
	t.Cleanup(remove)
	until(t, "the headset is there", func() bool { return nodeNamed(t, headset) })
	setDefault(t, headset)
	t.Cleanup(func() { setDefault(t, "spytify-null") })

	gone := make(chan string, 1)
	go func() {
		// Heard on the headset, then a moment into the music.
		for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
			if exec.Command("sh", "-c", "pw-link -l | grep -A1 '^"+headset+":playback_FL' | grep -q "+cableOut).Run() == nil {
				time.Sleep(leadIn + 2*time.Second)
				remove()
				gone <- ""
				return
			}
		}
		gone <- "the player was never heard on the headset"
	}()
	problems, logs := recorded(t, "basic", protect(load(t, "basic")))
	short := regexp.MustCompile(`does not match its source: .* -(\d+) frames$`)
	for _, p := range problems {
		m := short.FindStringSubmatch(p)
		if m == nil {
			t.Errorf("%s\n%s", p, logs)
			continue
		}
		if n, _ := strconv.Atoi(m[1]); n > 44100/20 || len(problems) > 1 {
			t.Errorf("%s: more than the headset's end explains\n%s", p, logs)
		}
	}
	if why := <-gone; why != "" {
		t.Error(why)
	}
}

// A recorder killed in the middle of a track leaves the player on the output
// it had, with nobody to put it back.
func TestProtectedPlayerSurvivesAKilledRecorder(t *testing.T) {
	requireSession(t)
	dir := t.TempDir()
	env := append(os.Environ(),
		"SPYTIFY_TARGET_PROCESS=fakeplayer",
		"SPYTIFY_SOCKET="+filepath.Join(dir, "s.sock"),
		"SPYTIFY_CONFIG="+filepath.Join(dir, "config.toml"),
		"XDG_STATE_HOME="+filepath.Join(dir, "state"),
	)
	var log bytes.Buffer
	player := exec.Command(filepath.Join(bin, "fakeplayer"), "--start-delay", startDelay.String(), "--lead-in", leadIn.String(), timelinePath("basic"))
	player.Env = env
	if err := player.Start(); err != nil {
		t.Fatal(err)
	}
	defer player.Process.Kill()
	daemon := exec.Command(filepath.Join(bin, "spytifyd"), "--once", "--idle-exit", "10s", "--wait-target", "10s",
		"--set", "output.dir="+filepath.Join(dir, "out"), "--set", "player.protect_output=true")
	daemon.Env, daemon.Stdout, daemon.Stderr = env, &log, &log
	if err := daemon.Start(); err != nil {
		t.Fatal(err)
	}
	until(t, "the player plays into the virtual output", func() bool { return sinkOf(t, "fakeplayer") == cable })
	time.Sleep(leadIn + time.Second)
	if err := daemon.Process.Signal(syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
	daemon.Wait()
	until(t, "the virtual output is gone", func() bool { return !nodeNamed(t, cable) })
	until(t, "the player plays on another output", func() bool { s := sinkOf(t, "fakeplayer"); return s != "" && s != cable })
}

func protected(t *testing.T, name string) { record(t, name, protect(load(t, name))) }

// protect is a timeline's first variant with the virtual output on.
func protect(tl *fake.Timeline) fake.Variant {
	variants := tl.Variants
	if len(variants) == 0 {
		variants = []fake.Variant{{Name: "default", Expect: tl.Expect}}
	}
	// One variant of each: the others change what is kept, not how it plays.
	v := variants[0]
	v.Settings = maps.Clone(v.Settings)
	if v.Settings == nil {
		v.Settings = map[string]any{}
	}
	v.Settings["player.protect_output"] = true
	return v
}

// setDefault makes a sink the default output, when it is there.
func setDefault(t *testing.T, name string) {
	for _, o := range dump(t) {
		if o.Type == "PipeWire:Interface:Node" && o.Info.Props["node.name"] == name {
			if out, err := exec.Command("wpctl", "set-default", strconv.Itoa(o.ID)).CombinedOutput(); err != nil {
				t.Errorf("wpctl set-default %s: %v %s", name, err, out)
			}
		}
	}
}

func until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(100 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("not within 15 s: %s", what)
}
