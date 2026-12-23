package core

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/testkit"
	"github.com/spytify/spytify/pkg/proto"
)

// onWaiting runs fn when the session first waits, its temp folder made.
func onWaiting(r *recorder, fn func()) {
	var once atomic.Bool
	r.onEvent = func(ev proto.Event) {
		var st proto.SessionStateEvent
		if ev.Method == proto.EventSessionState && ev.Decode(&st) == nil && st.State == proto.StateWaiting && once.CompareAndSwap(false, true) {
			fn()
		}
	}
}

func errorsOf(s *scenario) []proto.ErrorEvent {
	var out []proto.ErrorEvent
	for _, ev := range s.events.all() {
		var e proto.ErrorEvent
		if ev.Method == proto.EventError && ev.Decode(&e) == nil {
			out = append(out, e)
		}
	}
	return out
}

// The temp folder deleted while a session runs, by hand with the files
// around it, is made again for the next track.
func TestTempFolderDeletedIsMadeAgain(t *testing.T) {
	tl := loadTimeline(t, "basic")
	s := newScenario(t, tl, nil)
	onWaiting(s.events, func() {
		if err := os.RemoveAll(filepath.Join(s.out, ".spytify")); err != nil {
			t.Error(err)
		}
	})
	runWith(t, s, SessionOptions{EndOnStop: true})
	saved, skipped := outcome(t, s)
	if len(saved) != 3 || len(skipped) != 0 || len(errorsOf(s)) != 0 {
		t.Fatalf("saved %v skipped %v errors %v\n%s", saved, skipped, errorsOf(s), s.logs)
	}
}

// An output folder out of reach, its USB drive unplugged, stops the
// recording at once with an error that says so: nothing more can be
// recorded, this track included.
func TestOutputFolderGoneStopsTheRecording(t *testing.T) {
	tl := loadTimeline(t, "basic")
	s := newScenario(t, tl, nil)
	onWaiting(s.events, func() {
		// A file where the folder was: it cannot be made again.
		if err := os.RemoveAll(s.out); err != nil {
			t.Error(err)
		}
		if err := os.WriteFile(s.out, nil, 0o644); err != nil {
			t.Error(err)
		}
	})
	// Midnight Ferry ends at 5.5 s.
	var reached atomic.Bool
	s.player.At(5000, func() { reached.Store(true) })
	runWith(t, s, SessionOptions{EndOnStop: true})
	saved, skipped := outcome(t, s)
	if len(saved) != 0 || idOf(s, "Paper Lanterns") != "" {
		t.Fatalf("saved %v skipped %v\n%s", saved, skipped, s.logs)
	}
	// A track seen to start is said to be skipped, not left recording.
	if idOf(s, "Midnight Ferry") != "" && skipped["Midnight Ferry"] != proto.SkipIncomplete {
		t.Errorf("skipped %v", skipped)
	}
	if reached.Load() {
		t.Error("the recording waited for the track to end")
	}
	errs := errorsOf(s)
	if len(errs) != 1 || errs[0].Code != proto.ErrorOutputDir || !strings.HasPrefix(errs[0].Msg, "the output folder cannot be reached") {
		t.Fatalf("errors %+v", errs)
	}
}

// Without an output folder to write to, no recording starts, and the
// diagnostics say why.
func TestNoRecordingStartsWithoutAnOutputFolder(t *testing.T) {
	tl := loadTimeline(t, "basic")
	s := newScenario(t, tl, nil)
	if err := os.WriteFile(s.out, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := s.core.StartSession(SessionOptions{EndOnStop: true})
	var perr *proto.Error
	if !errors.As(err, &perr) || perr.Code != proto.CodeOutputDir {
		t.Fatalf("start: %v, want the output folder's error", err)
	}
	for _, c := range s.core.Info().Checks {
		if c.ID == proto.CheckOutputWritable && (c.OK || c.Detail == s.out) {
			t.Errorf("check %+v, want it failing with the reason", c)
		}
	}
}

// A track that cannot be saved because the output folder went, its USB
// drive unplugged after the track ended, stops the recording too.
func TestASaveWithTheOutputFolderGoneStopsTheRecording(t *testing.T) {
	dir := t.TempDir()
	// A file where the drive's folder was: the output folder cannot be
	// reached, nor made again.
	drive := filepath.Join(dir, "drive")
	if err := os.WriteFile(drive, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	store := testStore(t, dir, map[string]any{"output.dir": filepath.Join(drive, "Music")}, baseSettings)
	ff := testkit.Need(t, "ffmpeg", encode.Find)
	log, _ := NewLogger("", testWriter{t})
	rec := &recorder{}
	emit := func(method string, payload any) {
		raw, _ := json.Marshal(payload)
		rec.add(method, json.RawMessage(raw))
	}
	fin := newFinisher(store.Values, ff, emit, log)
	var lost atomic.Bool
	fin.lost = func() { lost.Store(true) }

	f := pcm.Format{Rate: 44100, Channels: 2, Sample: pcm.S16LE}
	frames := f.FramesFromMs(3000)
	take := testkit.WriteWAV(t, filepath.Join(dir, "take.wav"), f, pcm.Synth{Seed: 1}.Render(f, frames))
	fin.enqueue(finishJob{id: "s-1", info: meta.TrackInfo{Title: "Midnight Ferry", Artists: []string{"Neon Harbor"}, Album: "Harbor Lights", LengthMs: 3000},
		tmp: take, format: f, played: frames, length: frames})
	fin.close()

	var errs []proto.ErrorEvent
	skipped := false
	for _, ev := range rec.all() {
		var e proto.ErrorEvent
		if ev.Method == proto.EventError && ev.Decode(&e) == nil {
			errs = append(errs, e)
		}
		var sk proto.TrackSkippedEvent
		skipped = skipped || (ev.Method == proto.EventTrackSkipped && ev.Decode(&sk) == nil && sk.ID == "s-1" && sk.Reason == proto.SkipIncomplete)
	}
	if !lost.Load() || !skipped || len(errs) != 1 || errs[0].Code != proto.ErrorOutputDir || !strings.HasPrefix(errs[0].Msg, "the output folder cannot be reached, so the recording stopped") {
		t.Fatalf("lost %v, skipped %v, errors %+v", lost.Load(), skipped, errs)
	}
}

// With the output disk full, the recording ends at once with an error,
// and the player is paused when recorder.pause_on_disk_full asks for it.
func TestAFullDiskStopsTheRecording(t *testing.T) {
	old := diskFree
	diskFree = func(string) (int64, bool) { return 10 << 20, true }
	defer func() { diskFree = old }()
	for _, pause := range []bool{true, false} {
		tl := loadTimeline(t, "basic")
		s := newScenario(t, tl, map[string]any{"recorder.pause_on_disk_full": pause})
		s.run(t, tl)
		full := false
		for _, ev := range s.events.all() {
			if ev.Method == proto.EventTrackFinished {
				t.Errorf("pause %v: a track was saved on a full disk", pause)
			}
			var e proto.ErrorEvent
			if ev.Method == proto.EventError && ev.Decode(&e) == nil && e.Code == proto.ErrorDiskFull {
				full = true
			}
		}
		if !full {
			t.Errorf("pause %v: no disk_full error", pause)
		}
		time.Sleep(100 * time.Millisecond)
		if got := slices.Contains(s.player.Commands(), string(proto.CmdPause)); got != pause {
			t.Errorf("pause %v: the player was sent %v", pause, s.player.Commands())
		}
	}
}

// A take whose temp WAV is gone when the finisher opens it says, with no
// path, what was left (#970, SPYTIFY-12): whether the WAV and its folder
// are there, the temp WAVs the folder holds and those of another session,
// how long ago the session closed the take, whether Keep anyway was saving
// it, whether the output folder was changed since, and where it is.
func TestATakeWhoseTempFileIsGoneSaysWhatWasLeft(t *testing.T) {
	f := pcm.Format{Rate: 44100, Channels: 2, Sample: pcm.S16LE}
	for _, c := range []struct {
		name string
		// moved is an output folder changed since the session made its
		// temp folder, which was then removed with the take in it.
		moved bool
		want  map[string]string
	}{
		{"kept, folder there", false, map[string]string{
			"read.wav_exists": "no", "read.dir_exists": "yes", "read.dir_wavs": "2", "read.dir_wavs_other_sessions": "1",
			"read.kept": "yes", "read.output_changed": "no",
		}},
		{"output folder changed, old one removed", true, map[string]string{
			"read.wav_exists": "no", "read.dir_exists": "no", "read.kept": "yes", "read.output_changed": "yes",
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "out")
			tmpDir := filepath.Join(out, ".spytify")
			if c.moved {
				out = filepath.Join(dir, "other")
			}
			store := testStore(t, dir, map[string]any{"output.dir": out}, baseSettings)
			for _, d := range []string{tmpDir, out} {
				if err := os.MkdirAll(d, 0o755); err != nil {
					t.Fatal(err)
				}
			}
			// The session's take before, and one of another session.
			for _, name := range []string{"20261206-112617-002.wav", "20261206-090000-001.wav"} {
				testkit.WriteWAV(t, filepath.Join(tmpDir, name), f, pcm.Synth{Seed: 1}.Render(f, f.FramesFromMs(100)))
			}
			if c.moved {
				if err := os.RemoveAll(tmpDir); err != nil {
					t.Fatal(err)
				}
			}
			log, _ := NewLogger("", testWriter{t})
			rec := &recorder{}
			emit := func(method string, payload any) {
				raw, _ := json.Marshal(payload)
				rec.add(method, json.RawMessage(raw))
			}
			fin := newFinisher(store.Values, &encode.FFmpeg{Path: filepath.Join(dir, "no-ffmpeg")}, emit, log)
			frames := f.FramesFromMs(3000)
			// Kept with Keep anyway 46 s after the session closed it.
			fin.enqueue(finishJob{id: "20261206-112617-003", info: meta.TrackInfo{Title: "Track 2", Artists: []string{"Neon Harbor"}, LengthMs: 60000},
				tmp: filepath.Join(tmpDir, "20261206-112617-003.wav"), format: f, played: frames, length: f.FramesFromMs(60000),
				keep: true, partial: true, suffix: " (partial)", ended: time.Now().Add(-46 * time.Second)})
			fin.close()

			var errs []proto.ErrorEvent
			for _, ev := range rec.all() {
				var e proto.ErrorEvent
				if ev.Method == proto.EventError && ev.Decode(&e) == nil {
					errs = append(errs, e)
				}
			}
			if len(errs) != 1 || errs[0].Code != proto.ErrorRead {
				t.Fatalf("errors %+v, want one read error", errs)
			}
			facts := errs[0].Facts
			for k, v := range c.want {
				if facts[k] != v {
					t.Errorf("%s %q, want %q", k, facts[k], v)
				}
			}
			if c.moved {
				if _, ok := facts["read.dir_wavs"]; ok {
					t.Errorf("read.dir_wavs %q for a folder that is gone", facts["read.dir_wavs"])
				}
			}
			if ms, err := strconv.ParseInt(facts["read.ended_ms"], 10, 64); err != nil || ms < 46_000 || ms > 106_000 {
				t.Errorf("read.ended_ms %q, want about 46000", facts["read.ended_ms"])
			}
			for _, k := range []string{"output.cloud", "output.known"} {
				if _, ok := facts[k]; !ok {
					t.Errorf("no %s in %v", k, facts)
				}
			}
			for k, v := range facts {
				if strings.Contains(v, dir) {
					t.Errorf("%s %q holds a path", k, v)
				}
			}
		})
	}
}

// A track ffmpeg could not encode says, with no path, what may have kept
// it from writing: how long the file's path is, whether its folder was
// still there, where the output folder is and how much memory the
// computer had left (SPYTIFY-G).
func TestATrackThatCouldNotBeEncodedSaysWhatMayHaveKeptIt(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	store := testStore(t, dir, map[string]any{"output.dir": out}, baseSettings)
	if err := os.MkdirAll(out, 0o755); err != nil {
		t.Fatal(err)
	}
	log, _ := NewLogger("", testWriter{t})
	rec := &recorder{}
	emit := func(method string, payload any) {
		raw, _ := json.Marshal(payload)
		rec.add(method, json.RawMessage(raw))
	}
	// An ffmpeg that cannot be started, as Windows answers 0xc0000142.
	fin := newFinisher(store.Values, &encode.FFmpeg{Path: filepath.Join(dir, "no-ffmpeg")}, emit, log)

	f := pcm.Format{Rate: 44100, Channels: 2, Sample: pcm.S16LE}
	frames := f.FramesFromMs(3000)
	take := testkit.WriteWAV(t, filepath.Join(dir, "take.wav"), f, pcm.Synth{Seed: 1}.Render(f, frames))
	fin.enqueue(finishJob{id: "s-1", info: meta.TrackInfo{Title: "Midnight Ferry", Artists: []string{"Neon Harbor"}, Album: "Harbor Lights", LengthMs: 3000},
		tmp: take, format: f, played: frames, length: frames})
	fin.close()

	var errs []proto.ErrorEvent
	for _, ev := range rec.all() {
		var e proto.ErrorEvent
		if ev.Method == proto.EventError && ev.Decode(&e) == nil {
			errs = append(errs, e)
		}
	}
	if len(errs) != 1 || errs[0].Code != proto.ErrorEncode {
		t.Fatalf("errors %+v, want one encode error", errs)
	}
	facts := errs[0].Facts
	// The path is the output folder's, then the track's folders and name.
	if n, err := strconv.Atoi(facts["encode.part_len"]); err != nil || n <= len(out) || n > len(out)+200 {
		t.Errorf("encode.part_len %q, want the .part path's length, over the output folder's %d", facts["encode.part_len"], len(out))
	}
	if facts["encode.dir_exists"] != "yes" {
		t.Errorf("encode.dir_exists %q, want yes", facts["encode.dir_exists"])
	}
	for _, k := range []string{"output.cloud", "output.known", "system.physical_bytes"} {
		if _, ok := facts[k]; !ok {
			t.Errorf("no %s in %v", k, facts)
		}
	}
	for k, v := range facts {
		if strings.Contains(v, dir) {
			t.Errorf("%s %q holds a path", k, v)
		}
	}
}

// A track ffmpeg could not read also says what ffmpeg was given: the temp
// WAV's size when it was scanned and once ffmpeg failed, its frames and
// format, the frames trimmed to, how long after the scan ffmpeg started,
// and ffmpeg's first lines, which the error's text cuts (#936).
func TestATrackThatCouldNotBeEncodedSaysWhatFFmpegWasGiven(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the failing ffmpeg is a shell script")
	}
	for _, c := range []struct {
		name, action string
		trim         bool
		now          func(scan int) string
	}{
		{"truncated", `printf x > "$in"`, true, func(int) string { return "1" }},
		{"removed", `rm -f "$in"`, true, func(int) string { return "gone" }},
		{"unchanged, not trimmed", `:`, false, strconv.Itoa},
	} {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			out := filepath.Join(dir, "out")
			store := testStore(t, dir, map[string]any{"output.dir": out, "recorder.trim_silence": c.trim}, baseSettings)
			if err := os.MkdirAll(out, 0o755); err != nil {
				t.Fatal(err)
			}
			// An ffmpeg that does something to its input, then fails on it
			// with more lines than the error's text keeps.
			script := "#!/bin/sh\nwhile [ $# -gt 0 ]; do if [ \"$1\" = -i ]; then in=$2; break; fi; shift; done\n" + c.action + "\n" +
				"echo \"[in#0] Error opening input: Invalid data found when processing input\" >&2\n" +
				"echo \"Error opening input file $in.\" >&2\n" +
				"i=0; while [ $i -lt 40 ]; do echo \"what followed $i\" >&2; i=$((i+1)); done\nexit 1\n"
			ff := filepath.Join(dir, "ffmpeg")
			if err := os.WriteFile(ff, []byte(script), 0o755); err != nil {
				t.Fatal(err)
			}
			log, _ := NewLogger("", testWriter{t})
			rec := &recorder{}
			emit := func(method string, payload any) {
				raw, _ := json.Marshal(payload)
				rec.add(method, json.RawMessage(raw))
			}
			fin := newFinisher(store.Values, &encode.FFmpeg{Path: ff}, emit, log)

			f := pcm.Format{Rate: 44100, Channels: 2, Sample: pcm.S16LE}
			frames := f.FramesFromMs(3000)
			take := testkit.WriteWAV(t, filepath.Join(dir, "take.wav"), f, pcm.Synth{Seed: 1}.Render(f, frames))
			st, err := os.Stat(take)
			if err != nil {
				t.Fatal(err)
			}
			fin.enqueue(finishJob{id: "s-1", info: meta.TrackInfo{Title: "Midnight Ferry", Artists: []string{"Neon Harbor"}, Album: "Harbor Lights", LengthMs: 3000},
				tmp: take, format: f, played: frames, length: frames})
			fin.close()

			var errs []proto.ErrorEvent
			for _, ev := range rec.all() {
				var e proto.ErrorEvent
				if ev.Method == proto.EventError && ev.Decode(&e) == nil {
					errs = append(errs, e)
				}
			}
			if len(errs) != 1 || errs[0].Code != proto.ErrorEncode {
				t.Fatalf("errors %+v, want one encode error", errs)
			}
			facts := errs[0].Facts
			want := map[string]string{
				"encode.wav_bytes_scan": strconv.FormatInt(st.Size(), 10),
				"encode.wav_bytes_now":  c.now(int(st.Size())),
				"encode.wav_frames":     strconv.FormatInt(frames, 10),
				"encode.wav_format":     "44100/2/16",
			}
			if !c.trim {
				want["encode.trim_start"], want["encode.trim_end"] = "none", "none"
			}
			for k, v := range want {
				if facts[k] != v {
					t.Errorf("%s %q, want %q", k, facts[k], v)
				}
			}
			if c.trim {
				s, err1 := strconv.ParseInt(facts["encode.trim_start"], 10, 64)
				e, err2 := strconv.ParseInt(facts["encode.trim_end"], 10, 64)
				if err1 != nil || err2 != nil || s < 0 || e <= s || e > frames {
					t.Errorf("encode.trim_start %q, encode.trim_end %q: want frames of the take", facts["encode.trim_start"], facts["encode.trim_end"])
				}
			}
			if ms, err := strconv.ParseInt(facts["encode.scan_to_encode_ms"], 10, 64); err != nil || ms < 0 || ms > 60_000 {
				t.Errorf("encode.scan_to_encode_ms %q, want the time from the scan to ffmpeg", facts["encode.scan_to_encode_ms"])
			}
			head := facts["encode.ffmpeg_head"]
			if !strings.HasPrefix(head, "[in#0] Error opening input: Invalid data found") || !strings.Contains(head, "Error opening input file "+take) {
				t.Errorf("encode.ffmpeg_head %q, want ffmpeg's first lines", head)
			}
			if strings.Contains(head, "what followed 3") || len(head) > 610 {
				t.Errorf("encode.ffmpeg_head %q, want 5 lines at most", head)
			}
			if strings.Contains(errs[0].Msg, "[in#0]") {
				t.Errorf("the error's text %q holds ffmpeg's first line: the head shows nothing more", errs[0].Msg)
			}
		})
	}
}

// canDeny skips a test that needs a folder its user cannot write to.
func canDeny(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("needs a folder the test's user cannot write to")
	}
}

// readOnly makes dir refuse writes, access denied, as Windows' ransomware
// protection refuses them in a folder it holds.
func readOnly(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.Chmod(dir, 0o500)
}

// An output folder that refuses writes, access denied, fails its check as
// denied: the window says what may refuse it (#887). One that cannot be
// reached is not denied.
func TestADeniedOutputFolderFailsItsCheckAsDenied(t *testing.T) {
	tl := loadTimeline(t, "basic")
	canDeny(t)
	s := newScenario(t, tl, nil)
	denied := s.out
	if err := readOnly(denied); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(denied, 0o755) })
	check := func() proto.Check {
		for _, c := range s.core.Info().Checks {
			if c.ID == proto.CheckOutputWritable {
				return c
			}
		}
		t.Fatal("no output folder check")
		return proto.Check{}
	}
	if c := check(); c.OK || !slices.Equal(c.Args, []string{"denied"}) {
		t.Errorf("check %+v, want it failing as denied", c)
	}

	unreachable := newScenario(t, tl, nil)
	if err := os.WriteFile(unreachable.out, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s = unreachable
	if c := check(); c.OK || len(c.Args) != 0 {
		t.Errorf("check %+v, want it failing, not denied", c)
	}
}

// A take the output folder refuses to hold, access denied, is said to be
// denied, and the session goes on: the folder is still there (#887).
func TestATakeTheOutputFolderRefusesIsDenied(t *testing.T) {
	tl := loadTimeline(t, "basic")
	canDeny(t)
	s := newScenario(t, tl, nil)
	tmp := filepath.Join(s.out, ".spytify")
	t.Cleanup(func() { os.Chmod(tmp, 0o755) })
	onWaiting(s.events, func() {
		if err := readOnly(tmp); err != nil {
			t.Error(err)
		}
	})
	runWith(t, s, SessionOptions{EndOnStop: true})
	saved, _ := outcome(t, s)
	errs := errorsOf(s)
	if len(saved) != 0 || len(errs) == 0 {
		t.Fatalf("saved %v errors %+v\n%s", saved, errs, s.logs)
	}
	for _, e := range errs {
		if e.Code != proto.ErrorTempFile || !e.Denied || e.Msg == "" {
			t.Errorf("error %+v, want a temp file denied", e)
		}
	}
}
