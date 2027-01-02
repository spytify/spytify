package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/place"
	"github.com/spytify/spytify/pkg/proto"
)

// Keep anyway can save the last takes held, as many as
// recorder.keepable_takes says, 5 by default: each says it is keepable, the
// oldest goes with its audio once one more is held, and each held can be
// kept by its id, or the last one held with no id.
func TestKeepAnywayHoldsTheLastTakes(t *testing.T) {
	for name, c := range map[string]struct {
		extra map[string]any
		held  int
	}{"default": {nil, 5}, "1": {map[string]any{"recorder.keepable_takes": 1}, 1}, "3": {map[string]any{"recorder.keepable_takes": 3}, 3}, "999": {map[string]any{"recorder.keepable_takes": 999}, 7}} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			said := map[string][]bool{}
			k := &keeper{values: testStore(t, dir, c.extra).Values, emit: func(_ string, payload any) {
				e := payload.(proto.TrackKeepableEvent)
				said[e.ID] = append(said[e.ID], e.Keepable)
			}}
			var ids []string
			for i := range 7 {
				id := fmt.Sprintf("t-%d", i)
				tmp := filepath.Join(dir, id+".wav")
				if err := os.WriteFile(tmp, []byte("audio"), 0o644); err != nil {
					t.Fatal(err)
				}
				if !k.hold(finishJob{id: id, tmp: tmp, played: 1}, proto.SkipIncomplete, 1000) {
					t.Fatalf("%s not held", id)
				}
				ids = append(ids, id)
			}
			gone, held := ids[:len(ids)-c.held], ids[len(ids)-c.held:]
			for _, id := range gone {
				_, err := os.Stat(filepath.Join(dir, id+".wav"))
				if !slices.Equal(said[id], []bool{true, false}) || !os.IsNotExist(err) {
					t.Errorf("%s said %v, audio %v: want let go, its audio gone", id, said[id], err)
				}
				if _, ok := k.claim(id); ok {
					t.Errorf("%s kept once let go", id)
				}
			}
			for _, id := range held {
				if _, err := os.Stat(filepath.Join(dir, id+".wav")); !slices.Equal(said[id], []bool{true}) || err != nil {
					t.Errorf("%s said %v, audio %v: want held", id, said[id], err)
				}
			}
			if j, ok := k.claim(held[0]); !ok || j.id != held[0] {
				t.Errorf("the oldest held, %s: claimed %q, %v", held[0], j.id, ok)
			}
			if c.held > 1 {
				if j, ok := k.claim(""); !ok || j.id != ids[len(ids)-1] {
					t.Errorf("no id: claimed %q, %v, want the last one held", j.id, ok)
				}
			}
		})
	}
}

// Lowered, recorder.keepable_takes lets the oldest takes go as the next
// one is held, down to the new number.
func TestFewerKeepableTakesLetTheOldestGo(t *testing.T) {
	dir := t.TempDir()
	store := testStore(t, dir, nil)
	var let []string
	k := &keeper{values: store.Values, emit: func(_ string, payload any) {
		if e := payload.(proto.TrackKeepableEvent); !e.Keepable {
			let = append(let, e.ID)
		}
	}}
	for i := range 4 {
		k.hold(finishJob{id: fmt.Sprintf("t-%d", i), tmp: filepath.Join(dir, "none.wav"), played: 1}, proto.SkipIncomplete, 1000)
	}
	if _, _, _, err := store.Set(map[string]any{"recorder.keepable_takes": 2}); err != nil {
		t.Fatal(err)
	}
	k.hold(finishJob{id: "t-4", tmp: filepath.Join(dir, "none.wav"), played: 1}, proto.SkipIncomplete, 1000)
	if !slices.Equal(let, []string{"t-0", "t-1", "t-2"}) {
		t.Fatalf("let go %v, want the 3 oldest", let)
	}
}

// recorder.keepable_takes goes from 1 to 999: how many fit is the disk's
// to say.
func TestKeepableTakesGoFrom1To999(t *testing.T) {
	store := testStore(t, t.TempDir(), nil)
	for n, ok := range map[int]bool{0: false, 1: true, 999: true, 1000: false} {
		_, rejected, _, err := store.Set(map[string]any{"recorder.keepable_takes": n})
		if err != nil || (rejected["recorder.keepable_takes"] == "") != ok {
			t.Errorf("%d: rejected %v, %v, want taken %v", n, rejected, err, ok)
		}
	}
}

// The takes held give their room back, the oldest first, once the output
// folder's disk has less free than the recording needs, however many the
// setting allows; the log tells a take let go for the disk from one let go
// for the setting.
func TestAFullDiskLetsTheOldestHeldTakesGo(t *testing.T) {
	dir := t.TempDir()
	store := testStore(t, dir, map[string]any{"recorder.keepable_takes": 4})
	buf := &bytes.Buffer{}
	log, _ := NewLogger("", &syncWriter{w: buf})
	var let []string
	k := &keeper{values: store.Values, log: log, emit: func(_ string, payload any) {
		if e := payload.(proto.TrackKeepableEvent); !e.Keepable {
			let = append(let, e.ID)
		}
	}}
	var files []string
	hold := func(id string) {
		tmp := filepath.Join(dir, id+".wav")
		if err := os.WriteFile(tmp, []byte("audio"), 0o644); err != nil {
			t.Fatal(err)
		}
		files = append(files, tmp)
		k.hold(finishJob{id: id, info: meta.TrackInfo{Title: "Take " + id}, tmp: tmp, played: 1}, proto.SkipIncomplete, 1000)
	}
	for i := range 5 {
		hold(fmt.Sprintf("t-%d", i))
	}
	if !slices.Equal(let, []string{"t-0"}) {
		t.Fatalf("let go %v for the setting, want t-0", let)
	}
	// The disk is under the floor as long as 3 of the takes' files are
	// left.
	old := diskFree
	defer func() { diskFree = old }()
	diskFree = func(string) (int64, bool) {
		left := 0
		for _, f := range files {
			if _, err := os.Stat(f); err == nil {
				left++
			}
		}
		if left >= 3 {
			return place.MinFreeBytes - 100_000_000, true
		}
		return 2 * place.MinFreeBytes, true
	}
	k.fit()
	if !slices.Equal(let, []string{"t-0", "t-1", "t-2"}) {
		t.Fatalf("let go %v, want t-1 and t-2 for the disk", let)
	}
	if _, ok := k.claim("t-3"); !ok {
		t.Fatal("t-3 let go too")
	}
	var why []string
	for line := range strings.Lines(buf.String()) {
		if _, said, ok := strings.Cut(line, "can no longer be kept: "); ok {
			why = append(why, strings.TrimSpace(said))
		}
	}
	want := []string{
		"5 takes held, over recorder.keepable_takes",
		"only 168 MB free on the output folder's disk, under the 268 MB the recording needs",
		"only 168 MB free on the output folder's disk, under the 268 MB the recording needs",
	}
	if !slices.Equal(why, want) {
		t.Fatalf("logged %q, want %q", why, want)
	}
}
