package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

// A recorder hears the fake player's output go away, as the player's does
// when its headset is unplugged (#802): the fake player, the capture helper
// and a recorder, as they run on a desktop. Each case is today's behavior:
// one the recorder should change is changed here with it, and then fails
// without that change.
//
// It plays to an output and needs the capture helper, so it runs only with
// SPYTIFY_FAKE_E2E=1, SPYTIFY_FAKE_DEVICE naming an output nobody hears
// ("CABLE Input") and SPYTIFY_TAP the capture helper. Each case plays for
// about 20 s. The recorder's settings, socket and files are in a temporary
// folder.
func TestARecorderHearsTheFakePlayersOutputGoAway(t *testing.T) {
	if os.Getenv("SPYTIFY_FAKE_E2E") == "" {
		t.Skip("plays to an output through the capture helper and a recorder: SPYTIFY_FAKE_E2E=1, with SPYTIFY_FAKE_DEVICE and SPYTIFY_TAP")
	}
	device, tap := os.Getenv("SPYTIFY_FAKE_DEVICE"), os.Getenv("SPYTIFY_TAP")
	if device == "" || tap == "" {
		t.Fatal("SPYTIFY_FAKE_E2E needs SPYTIFY_FAKE_DEVICE, an output nobody hears, and SPYTIFY_TAP, the capture helper")
	}
	bin := t.TempDir()
	for pkg, exe := range map[string]string{".": "fakeplayer.exe", "../spytifyd": "spytifyd.exe"} {
		build := exec.Command("go", "build", "-o", filepath.Join(bin, exe), pkg)
		build.Env = append(os.Environ(), "CGO_ENABLED=0")
		if out, err := build.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", pkg, err, out)
		}
	}

	t.Run("a dropout is saved with its silence", func(t *testing.T) {
		r := recordOutage(t, bin, device, tap, `{"lost_at_ms": 4000, "then": "move", "gap_ms": 1500}`)
		a := r.saved(t, "Song A")
		t.Logf("Song A: %d ms, its silences %v", a.DurationMs, r.holes(t, a))
		if a.DurationMs < 7950 || a.DurationMs > 8050 {
			t.Errorf("Song A: %d ms; want 8000", a.DurationMs)
		}
		// Lost 3000 ms into Song A, back 1500 ms later: the sound stops
		// earlier by what the stream held unplayed, up to outputLead and
		// its buffer, and comes back on the player's clock.
		if holes := r.holes(t, a); len(holes) != 1 || holes[0].from < 2450 || holes[0].from > 2950 || holes[0].to < 4420 || holes[0].to > 4600 {
			t.Errorf("Song A's silences %v; want one, from 50 to 550 ms before 3000 ms in, to 4500", holes)
		}
		b := r.saved(t, "Song B")
		t.Logf("Song B: %d ms", b.DurationMs)
		if b.DurationMs < 8450 || b.DurationMs > 8560 {
			t.Errorf("Song B: %d ms; want 8500", b.DurationMs)
		}
		if holes := r.holes(t, b); len(holes) != 0 {
			t.Errorf("Song B's silences %v; want none", holes)
		}
		r.helperSaid(t, "has no active audio session", "plays to its output")
		if r.silent {
			t.Error("capture_silent for a dropout of 1.5 s")
		}
	})

	// The track is cut where its sound stopped: the recorder trims its
	// silent end and saves the rest, unmarked, as the whole track.
	cut := func(t *testing.T, r *outageRun) {
		t.Helper()
		a := r.saved(t, "Song A")
		t.Logf("Song A: %d ms", a.DurationMs)
		if a.DurationMs < 2450 || a.DurationMs > 2950 {
			t.Errorf("Song A: %d ms; want what played before the output went, 3000 ms but what the stream held", a.DurationMs)
		}
		if reason := r.skipped(t, "Song B"); reason != proto.SkipSilent {
			t.Errorf("Song B skipped as %q; want %q", reason, proto.SkipSilent)
		}
	}
	t.Run("a lost output cuts the track short", func(t *testing.T) {
		r := recordOutage(t, bin, device, tap, `{"lost_at_ms": 4000, "then": "stop"}`)
		cut(t, r)
		r.helperSaid(t, "has no active audio session", "only zeros")
	})
	t.Run("a stream of zeros cuts it short too", func(t *testing.T) {
		r := recordOutage(t, bin, device, tap, `{"lost_at_ms": 4000, "then": "silence"}`)
		cut(t, r)
		r.helperSaid(t, "only zeros")
		if strings.Contains(r.afterSound(), "has no active audio session") {
			t.Error("the stream of zeros is an inactive session")
		}
	})
}

// outageRun is what the recorder made of one run.
type outageRun struct {
	dir      string
	log      string
	titles   map[string]string // take id: title
	finished map[string][]proto.TrackFinishedEvent
	skips    map[string][]proto.SkipReason
	silent   bool
}

// recordOutage records the fake player playing two tracks, 1 s of silence
// first, with block as its audio_output.
func recordOutage(t *testing.T, bin, device, tap, block string) *outageRun {
	t.Helper()
	dir := t.TempDir()
	tl := filepath.Join(dir, "timeline.json")
	body := fmt.Sprintf(`{
  "name": "lost output", "rate": 48000, "seed": 11, "tail_ms": 500,
  "audio_output": %s,
  "items": [
    {"artist": "Fake Artist", "title": "Song A", "album": "Fake Album", "track_number": 1, "length_ms": 8000},
    {"artist": "Fake Artist", "title": "Song B", "album": "Fake Album", "track_number": 2, "length_ms": 8500, "gap_ms": 500}
  ]
}`, block)
	if err := os.WriteFile(tl, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(k) {
		case "CI", "SPYTIFY_REAL_OPEN", "SPYTIFY_SENTRY_DSN", "APPDATA", "LOCALAPPDATA", "SPYTIFY_CONFIG", "SPYTIFY_SOCKET", "SPYTIFY_TARGET_PROCESS", "SPYTIFY_TAP":
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"APPDATA="+filepath.Join(dir, "roaming"), "LOCALAPPDATA="+filepath.Join(dir, "local"),
		"SPYTIFY_CONFIG="+filepath.Join(dir, "config.toml"), "SPYTIFY_SOCKET="+filepath.Join(dir, "spytify.sock"),
		"SPYTIFY_TARGET_PROCESS=fakeplayer", "SPYTIFY_TAP="+tap)
	events := filepath.Join(dir, "events.jsonl")
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	rec := exec.CommandContext(ctx, filepath.Join(bin, "spytifyd.exe"), "--once", "--events", events, "--wait-target", "20s",
		"--set", "output.dir="+filepath.Join(dir, "out"), "--set", "encode.format=wav")
	fake := exec.CommandContext(ctx, filepath.Join(bin, "fakeplayer.exe"), "--device", device, "--start-delay", "1s", "--lead-in", "1s", tl)
	for name, c := range map[string]*exec.Cmd{"spytifyd": rec, "fakeplayer": fake} {
		out, err := os.Create(filepath.Join(dir, name+".log"))
		if err != nil {
			t.Fatal(err)
		}
		defer out.Close()
		c.Dir, c.Env, c.Stdout, c.Stderr = dir, env, out, out
	}
	if err := rec.Start(); err != nil {
		t.Fatal(err)
	}
	ferr := fake.Run()
	rerr := rec.Wait()
	logged, _ := os.ReadFile(filepath.Join(dir, "spytifyd.log"))
	if ferr != nil || rerr != nil {
		played, _ := os.ReadFile(filepath.Join(dir, "fakeplayer.log"))
		t.Fatalf("fakeplayer: %v; spytifyd: %v\n%s\n%s", ferr, rerr, played, logged)
	}
	r := &outageRun{dir: dir, log: string(logged), titles: map[string]string{},
		finished: map[string][]proto.TrackFinishedEvent{}, skips: map[string][]proto.SkipReason{}}
	f, err := os.Open(events)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	lines := bufio.NewScanner(f)
	lines.Buffer(nil, 1<<20)
	for lines.Scan() {
		var ev proto.Event
		if err := json.Unmarshal(lines.Bytes(), &ev); err != nil {
			t.Fatal(err)
		}
		switch ev.Method {
		case proto.EventTrackStarted:
			var p proto.TrackStartedEvent
			_ = ev.Decode(&p)
			r.titles[p.ID] = p.Title
		case proto.EventTrackFinished:
			var p proto.TrackFinishedEvent
			_ = ev.Decode(&p)
			r.finished[r.titles[p.ID]] = append(r.finished[r.titles[p.ID]], p)
		case proto.EventTrackSkipped:
			var p proto.TrackSkippedEvent
			_ = ev.Decode(&p)
			r.skips[r.titles[p.ID]] = append(r.skips[r.titles[p.ID]], p.Reason)
		case proto.EventError:
			var p proto.ErrorEvent
			_ = ev.Decode(&p)
			if p.Code == proto.ErrorCaptureSilent && p.Msg != "" {
				r.silent = true
			}
		}
	}
	t.Logf("recorded in %s", dir)
	return r
}

// saved is the one file of title, saved whole: not partial, not marked.
func (r *outageRun) saved(t *testing.T, title string) proto.TrackFinishedEvent {
	t.Helper()
	got := r.finished[title]
	if len(got) != 1 || len(r.skips[title]) != 0 {
		t.Fatalf("%s: saved %d times, skipped %v; want one file\n%s", title, len(got), r.skips[title], r.log)
	}
	if got[0].Partial || got[0].Muted || got[0].LowVolume {
		t.Errorf("%s: saved partial %v, muted %v, low volume %v; want whole", title, got[0].Partial, got[0].Muted, got[0].LowVolume)
	}
	return got[0]
}

// skipped is why title was not saved, when it was skipped once and never
// saved.
func (r *outageRun) skipped(t *testing.T, title string) proto.SkipReason {
	t.Helper()
	if len(r.skips[title]) != 1 || len(r.finished[title]) != 0 {
		t.Fatalf("%s: skipped %v, saved %d times; want one skip\n%s", title, r.skips[title], len(r.finished[title]), r.log)
	}
	return r.skips[title][0]
}

// span is a stretch of a file, in ms.
type span struct{ from, to int64 }

// holes are the stretches of a saved file at digital silence, under
// -80 dBFS for 20 ms or more: an output that goes away leaves zeros, where
// a fade between two tracks keeps some signal.
func (r *outageRun) holes(t *testing.T, track proto.TrackFinishedEvent) []span {
	t.Helper()
	f, data, err := pcm.ReadWAV(track.Path)
	if err != nil {
		t.Fatal(err)
	}
	win := f.FramesFromMs(5) * int64(f.FrameBytes())
	var holes []span
	from := int64(-1)
	for at := int64(0); at+win <= int64(len(data)); at += win {
		ms := at / win * 5
		if _, rms := f.Level(data[at : at+win]); rms < -80 {
			if from < 0 {
				from = ms
			}
			continue
		}
		if from >= 0 && ms-from >= 20 {
			holes = append(holes, span{from, ms})
		}
		from = -1
	}
	if from >= 0 && int64(len(data))/win*5-from >= 20 {
		holes = append(holes, span{from, int64(len(data)) / win * 5})
	}
	return holes
}

// afterSound is the recorder's log from the capture helper's first sound.
func (r *outageRun) afterSound() string {
	_, after, _ := strings.Cut(r.log, "capture: sound from process")
	return after
}

// helperSaid checks that the capture helper said each of lines, in that
// order, after its first sound.
func (r *outageRun) helperSaid(t *testing.T, lines ...string) {
	t.Helper()
	rest := r.afterSound()
	for _, l := range lines {
		_, after, ok := strings.Cut(rest, l)
		if !ok {
			t.Errorf("the capture helper did not say %q after its first sound, in this order: %q\n%s", l, lines, r.log)
			return
		}
		rest = after
	}
}
