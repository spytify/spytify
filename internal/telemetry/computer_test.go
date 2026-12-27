package telemetry

import (
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"github.com/denisbrodbeck/machineid"
	"github.com/getsentry/sentry-go"

	"github.com/spytify/spytify/internal/telemetry/fakesentry"
	"github.com/spytify/spytify/pkg/proto"
)

// countReads replaces the machine ID read with one that counts, and
// forgets the ID read before.
func countReads(t *testing.T) *atomic.Int32 {
	t.Helper()
	var n atomic.Int32
	saved := machineID
	forget := func() {
		computer.mu.Lock()
		computer.read, computer.id = false, ""
		computer.mu.Unlock()
	}
	machineID = func() (string, error) {
		n.Add(1)
		return "machine", nil
	}
	forget()
	t.Cleanup(func() {
		machineID = saved
		forget()
	})
	return &n
}

// The computer's ID is read only once the bug tracker is on, never at
// launch nor for what the app notes while it is off; then once.
func TestTheComputerIDWaitsForTheBugTracker(t *testing.T) {
	reads := countReads(t)
	srv := fakesentry.New(t)
	c := newClient(t, srv, Options{TracesSampleRate: 1, ProblemSampleRate: 1})
	c.SetEnabled(false)
	c.Breadcrumb("ui", "Record", nil)
	c.Log("launch", map[string]any{"ready": true})
	c.Count("track.saved", 1, nil)
	c.Distribution("cut.offset", -480, sentry.UnitMillisecond, nil)
	c.Step("launched")
	c.Problem("capture_stalled", "")
	now := time.Now()
	c.Measure("launch", now.Add(-time.Second), now, nil, nil)
	_ = c.SendCrash(Crash{Program: "spytifyd", Trace: trace})
	_ = c.SendChecks(Checks{Failing: []proto.Check{{Name: "ffmpeg found"}}}, "")
	time.Sleep(300 * time.Millisecond)
	if n := reads.Load(); n != 0 {
		t.Fatalf("the machine ID was read %d times with the bug tracker off", n)
	}

	c.SetEnabled(true)
	c.Measure("launch", now.Add(-time.Second), now, nil, nil)
	c.Flush(5 * time.Second)
	tx := srv.Wait(t, "transaction", 1)[0].JSON()
	if user, _ := tx["user"].(map[string]any); user["id"] != protect("machine") {
		t.Errorf("user %v, want the hash of the machine ID", user)
	}
	if n := reads.Load(); n != 1 {
		t.Errorf("the machine ID was read %d times, want once", n)
	}
}

// protect hashes as denisbrodbeck/machineid did, so that each computer
// keeps its ID across the update.
func TestTheHashIsMachineIDs(t *testing.T) {
	raw, err := machineid.ID()
	if err != nil {
		t.Skipf("no machine ID here: %v", err)
	}
	want, _ := machineid.ProtectedID("spytify")
	if got := protect(raw); got != want {
		t.Errorf("protect gives %s, machineid %s", got, want)
	}
}

// fakeComputer replaces the system's version and the computer's model.
func fakeComputer(t *testing.T, facts map[string]string) {
	t.Helper()
	saved := computerFacts
	computerFacts = func() map[string]string { return facts }
	t.Cleanup(func() { computerFacts = saved })
}

// contexts are an event's os and device contexts, as Sentry got them.
func contexts(t *testing.T, ev map[string]any) (system, device map[string]any) {
	t.Helper()
	all, _ := ev["contexts"].(map[string]any)
	system, _ = all["os"].(map[string]any)
	device, _ = all["device"].(map[string]any)
	return system, device
}

// Every report says the system's version and build and the computer's
// model and chip, along with the system's name and the architecture,
// which Sentry adds; what is not an os or device fact is left out.
func TestReportsSayTheSystemsVersionAndTheComputersModel(t *testing.T) {
	fakeComputer(t, map[string]string{"os.version": "15.1.1", "os.build": "24B91", "device.model": "Mac14,2",
		"device.cpu_description": "Apple M2", "go.heap_bytes": "1", "os": "x"})
	srv := fakesentry.New(t)
	c := newClient(t, srv, Options{ProblemSampleRate: 1})
	c.SetEnabled(true)
	now := time.Now()
	c.Measure("launch", now.Add(-time.Second), now, nil, nil)
	c.Problem("capture_stalled", "")
	c.Flush(5 * time.Second)
	launch := srv.Wait(t, "transaction", 1)[0].JSON()
	problem := srv.Wait(t, "event", 1)[0].JSON()
	for what, ev := range map[string]map[string]any{"launch": launch, "problem": problem} {
		system, device := contexts(t, ev)
		if system["name"] != runtime.GOOS || system["version"] != "15.1.1" || system["build"] != "24B91" || len(system) != 3 {
			t.Errorf("%s: os %v", what, system)
		}
		if device["model"] != "Mac14,2" || device["cpu_description"] != "Apple M2" || device["arch"] != runtime.GOARCH || device["num_cpu"] == nil || device["heap_bytes"] != nil {
			t.Errorf("%s: device %v", what, device)
		}
	}
}

// A crash says the system's version and the computer's model its run
// wrote with its vitals, or none, never the ones the app runs on when it
// sends it: the system may have been updated in between.
func TestACrashSaysTheSystemItRanOn(t *testing.T) {
	fakeComputer(t, map[string]string{"os.version": "15.2", "os.build": "24C101", "device.model": "Mac14,2"})
	srv := fakesentry.New(t)
	c := newClient(t, srv, Options{})
	c.SetEnabled(true)
	vitals := map[string]string{"written_at": "1796322512", "os.version": "15.1.1", "device.model": "Mac14,2", "device.cpu_description": "Apple M2"}
	for _, cr := range []Crash{
		{Program: "spytify-ui", Trace: trace, Time: time.Unix(1796322521, 0), Vitals: vitals},
		{Program: "spytifyd", Trace: trace, Time: time.Now()},
	} {
		if err := c.SendCrash(cr); err != nil {
			t.Fatal(err)
		}
	}
	for _, it := range srv.Wait(t, "event", 2) {
		ev := it.JSON()
		system, device := contexts(t, ev)
		got, _ := ev["contexts"].(map[string]any)["vitals"].(map[string]any)
		switch program := ev["tags"].(map[string]any)["program"]; program {
		case "spytify-ui":
			if system["name"] != runtime.GOOS || system["version"] != "15.1.1" || system["build"] != nil {
				t.Errorf("os %v, want the crashed run's", system)
			}
			if device["model"] != "Mac14,2" || device["cpu_description"] != "Apple M2" || device["arch"] != runtime.GOARCH {
				t.Errorf("device %v", device)
			}
			if got["written_at"] != "1796322512" || got["age_s"] != "9" || got["os.version"] != nil || got["device.model"] != nil {
				t.Errorf("vitals %v", got)
			}
		case "spytifyd":
			if system["name"] != runtime.GOOS || system["version"] != nil || device["model"] != nil || device["arch"] != runtime.GOARCH {
				t.Errorf("a crash without vitals: os %v, device %v", system, device)
			}
		default:
			t.Errorf("event of %v", program)
		}
	}
}
