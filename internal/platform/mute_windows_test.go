package platform

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
)

// TestMain lets the test binary stand in for spytify-tap.exe: started with
// SPYTIFY_FAKE_TAP_WORLD, it records and reads or sets the player's volume
// in the Windows that file holds, and exits.
func TestMain(m *testing.M) {
	if path := os.Getenv("SPYTIFY_FAKE_TAP_WORLD"); path != "" {
		os.Exit(fakeTap(path, os.Args[1:]))
	}
	os.Exit(m.Run())
}

// world is what Windows holds for the player, as measured for #1147: the
// active outputs, in the order Windows lists them, the player's audio
// sessions, and the volume Windows keeps for the player on each output. A
// volume set on one of the player's sessions, playing or not, is kept for
// the player on that output, and its next session there starts from it,
// even once the session set is gone. The player keeps a session, not
// playing, on an output it left, until Windows drops it.
type world struct {
	Outputs  []string
	Sessions []session
	Kept     map[string]float64
}

// session is one of the player's audio sessions: the output it is on,
// whether the player plays to it, and its volume.
type session struct {
	Output string
	Plays  bool
	Volume float64
}

// play has the player play to output: its session there, or a new one,
// which starts at the volume kept there. Its sessions elsewhere stay, not
// playing.
func (w *world) play(output string) {
	found := false
	for i := range w.Sessions {
		s := &w.Sessions[i]
		s.Plays = s.Output == output
		found = found || s.Plays
	}
	if !found {
		v, ok := w.Kept[output]
		if !ok {
			v = 1
		}
		w.Sessions = append(w.Sessions, session{output, true, v})
	}
}

// drop has Windows drop the player's session on output.
func (w *world) drop(output string) {
	w.Sessions = slices.DeleteFunc(w.Sessions, func(s session) bool { return s.Output == output })
}

// plug has output come, or go with the player's session there.
func (w *world) plug(output string, on bool) {
	w.Outputs = slices.DeleteFunc(w.Outputs, func(o string) bool { return o == output })
	if on {
		w.Outputs = append(w.Outputs, output)
	} else {
		w.drop(output)
	}
}

// playing is the output the player plays to, "" for none.
func (w world) playing() string {
	for _, s := range w.Sessions {
		if s.Plays {
			return s.Output
		}
	}
	return ""
}

// volume is the volume of the player's session on output.
func (w world) volume(output string) string {
	for _, s := range w.Sessions {
		if s.Output == output {
			return fmt.Sprintf("%.3f", s.Volume)
		}
	}
	return "no session"
}

// change runs f on the world in path, the stand-ins and the test one at a
// time, and writes it back if f changed it.
func change(path string, f func(*world)) error {
	lock := path + ".lock"
	for deadline := time.Now().Add(10 * time.Second); os.Mkdir(lock, 0o700) != nil; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			return fmt.Errorf("%s held for 10 s", lock)
		}
	}
	defer os.Remove(lock)
	var w world
	was, err := os.ReadFile(path)
	if err == nil {
		if err := json.Unmarshal(was, &w); err != nil {
			return err
		}
	}
	if w.Kept == nil {
		w.Kept = map[string]float64{}
	}
	f(&w)
	b, err := json.Marshal(w)
	if err != nil || string(b) == string(was) {
		return err
	}
	return os.WriteFile(path, b, 0o600)
}

// fakeTap is spytify-tap.exe in the world in path: with --get-volume or
// --set-volume [--output <id>]..., what volume.h does there; without, a
// recording of the output the player plays to, which says "plays to its
// output" as the player plays there and exits 3 once it plays to another.
func fakeTap(path string, args []string) int {
	get, set, v := false, false, 0.0
	var outputs []string
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--get-volume":
			get = true
		case args[i] == "--set-volume" && i+1 < len(args):
			set = true
			i++
			v, _ = strconv.ParseFloat(args[i], 64)
		case args[i] == "--output" && i+1 < len(args):
			i++
			outputs = append(outputs, args[i])
		}
	}
	if get || set {
		found, first := 0, 0.0
		var reached []string
		err := change(path, func(w *world) {
			for _, o := range w.Outputs {
				if len(outputs) > 0 && !slices.Contains(outputs, o) {
					continue
				}
				for i := range w.Sessions {
					s := &w.Sessions[i]
					if s.Output != o {
						continue
					}
					if found++; set {
						s.Volume, w.Kept[o] = v, v
						if !slices.Contains(reached, o) {
							reached = append(reached, o)
						}
					} else if found == 1 {
						first = s.Volume
					}
				}
			}
		})
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "spytify-tap: %v\n", err)
			return 1
		case found == 0:
			os.Stderr.WriteString("spytify-tap: process 1 has no audio session yet\n")
			return 4
		case get:
			fmt.Printf("%.3f\n", first)
		}
		for _, o := range reached {
			fmt.Println(o)
		}
		return 0
	}
	look := func() (w world) {
		change(path, func(now *world) { w = *now })
		return w
	}
	w := look()
	from := w.playing()
	fmt.Fprintf(os.Stderr, "spytify-tap: recording 1 at 48000 Hz, the mix rate of %s\n", from)
	os.Stdout.WriteString("SPYTIFY-TAP f32le 48000 2\n")
	chunk := make([]byte, 3840) // 10 ms at 48 kHz, stereo float
	plays := false
	for {
		switch now := look().playing(); {
		case now != "" && now != from:
			os.Stderr.WriteString("spytify-tap: the output device of process 1 changed\n")
			return 3
		case (now == from) != plays:
			plays = now == from
			if plays {
				os.Stderr.WriteString("spytify-tap: process 1 plays to its output\n")
			} else {
				os.Stderr.WriteString("spytify-tap: process 1 has no active audio session\n")
			}
		}
		if _, err := os.Stdout.Write(chunk); err != nil {
			return 0
		}
		time.Sleep(10 * time.Millisecond)
	}
}

const cable, headset = "{cable}", "{headset}"

// record starts the Windows backends on the world in a file of their own,
// the test binary standing in for the player and for spytify-tap.exe, with
// the player playing to the cable. It gives the world's file, the player's
// volume and the outputs the capture says the player plays to.
func record(t *testing.T) (string, meta.NowPlaying, <-chan capture.Output) {
	path := filepath.Join(t.TempDir(), "world.json")
	t.Setenv("SPYTIFY_FAKE_TAP_WORLD", path)
	mustChange(t, path, func(w *world) {
		w.plug(cable, true)
		w.play(cable)
	})
	player := target.Target{ProcessNames: []string{filepath.Base(os.Args[0])}}
	c, np, err := Backends{TapHelper: os.Args[0], Logf: t.Logf}.New(player)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	if _, err := c.Open(ctx, player); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		c.Close()
	})
	go func() {
		for range c.Frames() {
		}
	}()
	outputs := c.(capture.Outputter).Outputs()
	plays(t, outputs, cable)
	return path, np, outputs
}

func mustChange(t *testing.T, path string, f func(*world)) {
	t.Helper()
	if err := change(path, f); err != nil {
		t.Fatal(err)
	}
}

// plays waits for the capture to record from output.
func plays(t *testing.T, outputs <-chan capture.Output, output string) {
	t.Helper()
	deadline := time.After(10 * time.Second)
	for {
		select {
		case o := <-outputs:
			if o.Name == output {
				return
			}
		case <-deadline:
			t.Fatalf("the capture never recorded from %s", output)
		}
	}
}

// volumeOn waits up to 5 s for the player's session on output to be at
// want, and says what it is.
func volumeOn(t *testing.T, path, output, want string) string {
	t.Helper()
	var got string
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		mustChange(t, path, func(w *world) { got = w.volume(output) })
		if got == want || time.Now().After(deadline) {
			return got
		}
	}
}

// The user's run of 2 January 2027 11:35–11:38 (#1147): the player plays to
// the cable, moves to a Bluetooth headset, an ad is muted, the headset goes
// to sleep during the ad and the player goes back to its session on the
// cable, the ad ends, and the headset comes back. The player plays there at
// the volume it had before the ad, not at the 0 Windows kept for it, and
// the rest of the ad stays silent on the cable.
func TestAHeadsetAsleepDuringAMutedAdGetsItsVolumeBack(t *testing.T) {
	path, np, outputs := record(t)
	mustChange(t, path, func(w *world) {
		w.plug(headset, true)
		w.play(headset)
	})
	plays(t, outputs, headset)
	if err := np.SetVolume(0); err != nil {
		t.Fatal(err)
	}
	mustChange(t, path, func(w *world) {
		w.plug(headset, false)
		w.play(cable)
	})
	plays(t, outputs, cable)
	if got := volumeOn(t, path, cable, "0.000"); got != "0.000" {
		t.Errorf("the cable's volume, the player back on it during the ad, is %s, want 0.000", got)
	}
	if err := np.SetVolume(1); err != nil {
		t.Fatal(err)
	}
	mustChange(t, path, func(w *world) {
		w.plug(headset, true)
		w.play(headset)
	})
	plays(t, outputs, headset)
	if got := volumeOn(t, path, headset, "1.000"); got != "1.000" {
		t.Errorf("the headset's volume, the player back on it, is %s, want 1.000", got)
	}
}

// The first time, on 1 January 2027 (#1147): the player left the cable for
// the headset, keeping its session on the cable, not playing, which the
// ad's mute set to 0. Windows dropped that session before the ad ended.
// When the headset went to sleep, the player came back to the cable at the
// volume it had before the ad, not at the 0 Windows kept for it.
func TestASessionLeftOnTheCableGetsItsVolumeBack(t *testing.T) {
	path, np, outputs := record(t)
	mustChange(t, path, func(w *world) {
		w.plug(headset, true)
		w.play(headset)
	})
	plays(t, outputs, headset)
	if err := np.SetVolume(0); err != nil {
		t.Fatal(err)
	}
	mustChange(t, path, func(w *world) { w.drop(cable) })
	if err := np.SetVolume(1); err != nil {
		t.Fatal(err)
	}
	mustChange(t, path, func(w *world) {
		w.plug(headset, false)
		w.play(cable)
	})
	plays(t, outputs, cable)
	if got := volumeOn(t, path, cable, "1.000"); got != "1.000" {
		t.Errorf("the cable's volume, the player back on it, is %s, want 1.000", got)
	}
}

// Paused, the player has no audio session left (measured on 1 January 2027
// at 21:40 and 21:47): the volume given back when the ad ends reaches no
// output. The player plays again on the cable at the volume it had before
// the ad, not at the 0 Windows kept for it.
func TestAnAdEndingWhileThePlayerHasNoSessionGivesTheVolumeBackOnceItPlays(t *testing.T) {
	path, np, _ := record(t)
	if err := np.SetVolume(0); err != nil {
		t.Fatal(err)
	}
	mustChange(t, path, func(w *world) { w.drop(cable) })
	if err := np.SetVolume(1); !errors.Is(err, capture.ErrNoSession) {
		t.Fatalf("the volume given back with no session: %v, want ErrNoSession", err)
	}
	mustChange(t, path, func(w *world) { w.play(cable) })
	if got := volumeOn(t, path, cable, "1.000"); got != "1.000" {
		t.Errorf("the cable's volume, the player playing again, is %s, want 1.000", got)
	}
}
