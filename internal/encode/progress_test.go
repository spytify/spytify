package encode

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/pkg/proto"
)

// reports collects what a job's runs report.
type reports struct {
	mu   sync.Mutex
	list []Progress
}

func (r *reports) add(p Progress) {
	r.mu.Lock()
	r.list = append(r.list, p)
	r.mu.Unlock()
}

func (r *reports) all() []Progress {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Progress(nil), r.list...)
}

// Each run says where it is in the audio, as it starts and then while it
// runs, the loudness pass apart from the encode, and never once Encode
// returned: a window would show a take still encoding after its file was
// saved.
func TestEachRunReportsWhereItIsInTheAudio(t *testing.T) {
	old := progressEvery
	progressEvery = 200 * time.Millisecond
	t.Cleanup(func() { progressEvery = old })
	r := &reports{}
	if _, err := fakeEncode(t, "quick", func(j *Job) {
		j.Normalize, j.TargetLUFS = true, -14
		j.Progress = r.add
	}); err != nil {
		t.Fatal(err)
	}
	got := r.all()
	var phases []proto.EncodePhase
	last := map[proto.EncodePhase]time.Duration{}
	for _, p := range got {
		if len(phases) == 0 || phases[len(phases)-1] != p.Phase {
			phases = append(phases, p.Phase)
			if p.Done != 0 {
				t.Errorf("%s began at %v, not 0", p.Phase, p.Done)
			}
		}
		if p.Done < last[p.Phase] {
			t.Errorf("%s went back from %v to %v", p.Phase, last[p.Phase], p.Done)
		}
		last[p.Phase] = p.Done
		if p.Idle >= time.Second {
			t.Errorf("%s still for %v at %v while the fake moves every 100 ms", p.Phase, p.Idle, p.Done)
		}
	}
	if len(phases) != 2 || phases[0] != proto.PhaseLoudness || phases[1] != proto.PhaseEncode {
		t.Fatalf("phases %v, want loudness then encode", phases)
	}
	for _, ph := range phases {
		if last[ph] < 500*time.Millisecond {
			t.Errorf("%s reported only up to %v of the 2 s the fake went through", ph, last[ph])
		}
	}
	time.Sleep(2 * progressEvery)
	if n := len(r.all()); n != len(got) {
		t.Fatalf("%d reports after Encode returned", n-len(got))
	}
}

// A run that does not move says for how long, until it is stopped.
func TestAStalledRunReportsHowLongItIsStill(t *testing.T) {
	old := progressEvery
	progressEvery = 200 * time.Millisecond
	t.Cleanup(func() { progressEvery = old })
	r := &reports{}
	if _, err := fakeEncode(t, "hang", func(j *Job) { j.Progress = r.add }); !errors.Is(err, ErrStalled) {
		t.Fatalf("err = %v, want ErrStalled", err)
	}
	var still time.Duration
	for _, p := range r.all() {
		still = max(still, p.Idle)
	}
	if still < stallAfter/2 || still >= stallAfter {
		t.Fatalf("reported still for at most %v, stopped at %v", still, stallAfter)
	}
}
