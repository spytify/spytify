package crash

import (
	"path/filepath"
	"regexp"
	"runtime"
	"testing"
	"time"
)

// Computer reads the macOS version and build and the Mac's model and chip
// from the kernel; elsewhere it has nothing yet.
func TestComputerSaysTheSystemsVersionAndTheModel(t *testing.T) {
	got := Computer()
	t.Logf("computer %v", got)
	if runtime.GOOS != "darwin" {
		if got != nil {
			t.Errorf("computer %v on %s", got, runtime.GOOS)
		}
		return
	}
	if !regexp.MustCompile(`^\d+\.\d+(\.\d+)?$`).MatchString(got["os.version"]) || got["os.build"] == "" ||
		got["device.model"] == "" || got["device.cpu_description"] == "" || len(got) != 4 {
		t.Errorf("computer %v", got)
	}
}

// The vitals carry the system's version and the computer's model from
// their first write, so that a crash gives the ones it ran on.
func TestVitalsSayTheSystemTheyRunOn(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("only macOS has these facts yet")
	}
	path := filepath.Join(t.TempDir(), "spytify-ui.crash.log")
	Vitals(path, func() map[string]string { return map[string]string{"ui.rows": "3"} })
	var got map[string]string
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if got = ReadVitals(path); got["ui.rows"] == "3" {
			break
		}
	}
	want := Computer()
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if len(want) == 0 || got["ui.rows"] != "3" || got["go.goroutines"] == "" {
		t.Errorf("vitals %v", got)
	}
}
