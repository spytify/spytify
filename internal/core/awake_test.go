package core

import (
	"errors"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/testkit"
)

// A session keeps the computer awake from its start until its takes are
// saved, and records all the same when the system refuses.
func TestASessionKeepsTheComputerAwake(t *testing.T) {
	testkit.Need(t, "ffmpeg", encode.Find)
	for _, refused := range []bool{false, true} {
		dir := t.TempDir()
		player, err := fake.NewPlayer(loadTimeline(t, "basic"), false)
		if err != nil {
			t.Fatal(err)
		}
		log, _ := NewLogger("", nil)
		var asked, released atomic.Int32
		c := New(Options{
			Env:      target.Env{Target: target.Target{ProcessNames: []string{"fakeplayer"}}, FFmpeg: "ffmpeg", StateDir: filepath.Join(dir, "state")},
			Store:    testStore(t, dir, map[string]any{"output.dir": filepath.Join(dir, "out")}),
			Log:      log,
			Backends: healthyBackends{healthyBackend{fake.NewBackend(player)}},
			FindProcess: func(target.Target) (target.Process, bool) {
				return target.Process{PID: 7, Name: "fakeplayer"}, true
			},
			KeepAwake: func() (func(), error) {
				asked.Add(1)
				if refused {
					return nil, errors.New("refused")
				}
				return func() { released.Add(1) }, nil
			},
		})
		rec := &recorder{}
		c.SetBroadcaster(rec.add)
		if _, err := c.StartSession(SessionOptions{EndOnStop: true}); err != nil {
			t.Fatal(err)
		}
		c.Wait()
		want := int32(1)
		if refused {
			want = 0
		}
		if asked.Load() != 1 || released.Load() != want {
			t.Errorf("refused %v: asked %d times, released %d; want 1 and %d", refused, asked.Load(), released.Load(), want)
		}
		if files, _ := filepath.Glob(filepath.Join(dir, "out", "*", "*", "*.mp3")); len(files) == 0 {
			t.Errorf("refused %v: nothing was recorded", refused)
		}
	}
}
