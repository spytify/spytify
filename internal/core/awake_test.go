package core

import (
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/testkit"
)

// awakeCore records the timelines, one per session, with
// recorder.keep_awake turned on, keeping the computer awake with keep.
func awakeCore(t *testing.T, dir string, keep func() (func(), error), timelines ...string) *Core {
	t.Helper()
	return awakeCoreWith(t, dir, map[string]any{"recorder.keep_awake": true}, keep, timelines...)
}

// awakeCoreWith records the timelines with these settings, the others at
// their defaults.
func awakeCoreWith(t *testing.T, dir string, values map[string]any, keep func() (func(), error), timelines ...string) *Core {
	t.Helper()
	players := &playersInTurn{}
	for _, name := range timelines {
		player, err := fake.NewPlayer(loadTimeline(t, name), false)
		if err != nil {
			t.Fatal(err)
		}
		players.players = append(players.players, player)
	}
	log, _ := NewLogger("", nil)
	c := New(Options{
		Env:      target.Env{Target: target.Target{ProcessNames: []string{"fakeplayer"}}, FFmpeg: "ffmpeg", StateDir: filepath.Join(dir, "state")},
		Store:    testStore(t, dir, map[string]any{"output.dir": filepath.Join(dir, "out")}, values),
		Log:      log,
		Backends: players,
		FindProcess: func(target.Target) (target.Process, bool) {
			return target.Process{PID: 7, Name: "fakeplayer"}, true
		},
		KeepAwake: keep,
	})
	rec := &recorder{}
	c.SetBroadcaster(rec.add)
	return c
}

// savedFiles counts the files saved in dir's output folder.
func savedFiles(dir string) int32 {
	files, _ := filepath.Glob(filepath.Join(dir, "out", "*", "*", "*.mp3"))
	return int32(len(files))
}

// With recorder.keep_awake on, a session keeps the computer awake from its
// start until its last take is saved, and records all the same when the
// system refuses.
func TestASessionKeepsTheComputerAwake(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	for _, refused := range []bool{false, true} {
		dir := t.TempDir()
		var asked, released, heldAt, releasedAt atomic.Int32
		heldAt.Store(-1)
		releasedAt.Store(-1)
		c := awakeCore(t, dir, func() (func(), error) {
			asked.Add(1)
			heldAt.Store(savedFiles(dir))
			if refused {
				return nil, errors.New("refused")
			}
			return func() {
				released.Add(1)
				releasedAt.Store(savedFiles(dir))
			}, nil
		}, "basic")
		if _, err := c.StartSession(SessionOptions{EndOnStop: true}); err != nil {
			t.Fatal(err)
		}
		c.Wait()
		saved := savedFiles(dir)
		if saved == 0 {
			t.Fatalf("refused %v: nothing was recorded", refused)
		}
		want := int32(1)
		if refused {
			want = 0
		}
		if asked.Load() != 1 || released.Load() != want {
			t.Errorf("refused %v: asked %d times, released %d; want 1 and %d", refused, asked.Load(), released.Load(), want)
		}
		if n := heldAt.Load(); n != 0 {
			t.Errorf("refused %v: asked once %d files were saved, want before the first", refused, n)
		}
		if n := releasedAt.Load(); !refused && n != saved {
			t.Errorf("released with %d of the session's %d files saved, want after the last", n, saved)
		}
	}
}

// A system that never answers holds up nothing: the next session's takes
// are saved, the recorder shuts down, and each hold is let go once it
// comes.
func TestAHoldThatNeverAnswersHoldsUpNothing(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	dir := t.TempDir()
	answer := make(chan struct{})
	var once sync.Once
	t.Cleanup(func() { once.Do(func() { close(answer) }) })
	var asked, released atomic.Int32
	c := awakeCore(t, dir, func() (func(), error) {
		asked.Add(1)
		<-answer
		return func() { released.Add(1) }, nil
	}, "basic", "artists")

	within := func(what string, d time.Duration, ok func() bool) {
		t.Helper()
		for end := time.Now().Add(d); !ok(); time.Sleep(20 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%s: not after %s (%d files saved)", what, d, savedFiles(dir))
			}
		}
	}
	// over reports whether the last session started is over, its takes
	// handed to the finisher.
	over := func() bool {
		c.mu.Lock()
		done := c.done
		c.mu.Unlock()
		select {
		case <-done:
			return true
		default:
			return false
		}
	}

	if _, err := c.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	within("the first session ended", time.Minute, over)
	nextSecond()
	if _, err := c.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	within("the second session's takes saved", time.Minute, func() bool { return over() && savedFiles(dir) == 6 })

	shut := make(chan struct{})
	go func() { c.Shutdown(false); close(shut) }()
	within("the shutdown", time.Minute, func() bool {
		select {
		case <-shut:
			return true
		default:
			return false
		}
	})
	if n := asked.Load(); n != 2 {
		t.Errorf("asked %d times, want once per session", n)
	}
	if n := released.Load(); n != 0 {
		t.Errorf("released %d holds that never came", n)
	}

	once.Do(func() { close(answer) })
	within("both holds let go once they came", 5*time.Second, func() bool { return released.Load() == 2 })
}

// With the default settings, recorder.keep_awake is off: a session asks for
// no hold from its start to its end, and records all the same. Turned on, the
// next session asks.
func TestTheComputerMaySleepByDefault(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	dir := t.TempDir()
	var asked, released atomic.Int32
	c := awakeCoreWith(t, dir, nil, func() (func(), error) {
		asked.Add(1)
		return func() { released.Add(1) }, nil
	}, "basic", "artists")
	if _, err := c.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if n := savedFiles(dir); n != 3 {
		t.Fatalf("%d files saved with the default settings, want 3", n)
	}
	if n := asked.Load(); n != 0 {
		t.Fatalf("asked %d times with the default settings", n)
	}

	if _, rejected, _, err := c.store.Set(map[string]any{"recorder.keep_awake": true}); err != nil || len(rejected) > 0 {
		t.Fatalf("turning keep_awake on: %v %v", rejected, err)
	}
	nextSecond()
	if _, err := c.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	c.Wait()
	if asked.Load() != 1 || released.Load() != 1 {
		t.Errorf("the session after keep_awake was turned on asked %d times and released %d, want 1 and 1", asked.Load(), released.Load())
	}
}
