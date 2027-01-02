package core

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"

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
	}{"default": {nil, 5}, "1": {map[string]any{"recorder.keepable_takes": 1}, 1}, "3": {map[string]any{"recorder.keepable_takes": 3}, 3}} {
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
