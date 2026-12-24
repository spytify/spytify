package crash

import (
	"path/filepath"
	"testing"
	"time"
)

// A write that comes later by the wall clock than by the program's own
// says the computer slept; a minute or less of difference, as when the
// clock is set, does not.
func TestVitalsSayWhenTheComputerWoke(t *testing.T) {
	var s lastSleep
	t0 := time.Unix(1_800_000_000, 0)
	s.tick(t0, 0)
	s.tick(t0.Add(time.Minute), time.Minute)
	s.tick(t0.Add(2*time.Minute+50*time.Second), 2*time.Minute)
	if got := s.vitals(); got != nil {
		t.Fatalf("awake all along, vitals %v", got)
	}

	woke := t0.Add(3 * time.Hour)
	s.tick(woke, 3*time.Minute)
	s.tick(woke.Add(time.Minute), 4*time.Minute)
	got := s.vitals()
	// 2 h 57 min 10 s by the wall clock, 1 min of them awake.
	if got["woke_at"] != "1800010800" || got["slept_s"] != "10570" {
		t.Errorf("vitals %v", got)
	}

	path := filepath.Join(t.TempDir(), "spytify-ui.crash.log")
	if err := writeVitals(VitalsOf(path), t0, woke, withFacts(s.vitals(), nil)); err != nil {
		t.Fatal(err)
	}
	if r := ReadVitals(path); r["woke_at"] != "1800010800" || r["slept_s"] != "10570" || r["go.goroutines"] == "" {
		t.Errorf("written %v", r)
	}
}
