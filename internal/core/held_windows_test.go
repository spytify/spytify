package core

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"golang.org/x/sys/windows"
)

// A take that a program reads a moment after ffmpeg wrote it, as a virus
// scanner, a cloud drive or an indexer does, is saved once let go, and the
// log says the rename was refused. The rename failed at once, and the take
// was lost (#774, SPYTIFY-E).
func TestATakeHeldAMomentAfterItsEncodeIsSaved(t *testing.T) {
	s, ff := fakeScenario(t, "basic", "gate", nil)
	if _, err := s.core.StartSession(SessionOptions{EndOnStop: true}); err != nil {
		t.Fatal(err)
	}
	// ffmpeg opens its file as it starts. The test then reads it, sharing
	// reads and writes but not a rename, as a scanner does.
	var part string
	waitFor(t, func() bool {
		parts, _ := filepath.Glob(filepath.Join(s.out, "*Midnight Ferry*.part"))
		if len(parts) == 1 {
			part = parts[0]
		}
		return part != ""
	}, "Midnight Ferry's .part")
	name, err := windows.UTF16PtrFromString(part)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	letGo := sync.OnceFunc(func() { windows.CloseHandle(h) })
	t.Cleanup(letGo)
	ff.open(t)
	refused := func() bool { return strings.Contains(s.logs.String(), "try 1 of 7 refused") }
	waitFor(t, func() bool { return refused() || len(errorsOf(s)) > 0 }, "rename of Midnight Ferry")
	if !refused() {
		t.Fatalf("the rename was not tried again: errors %+v\n%s", errorsOf(s), s.logs)
	}
	letGo()
	s.core.Wait()
	if saved, skipped := outcome(t, s); len(saved) != 3 || len(skipped) != 0 {
		t.Errorf("saved %v skipped %v, want the 3 tracks saved\n%s", saved, skipped, s.logs)
	}
	if !strings.Contains(s.logs.String(), "renamed at try") {
		t.Errorf("no rename after the refusal in the log:\n%s", s.logs)
	}
	for _, e := range errorsOf(s) {
		t.Errorf("%s: %s", e.Code, e.Msg)
	}
}
