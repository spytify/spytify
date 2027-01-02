package place

import "testing"

// Windows says how much space a folder's disk has left, so that, as on
// Linux and macOS, no track starts with too little of it to be saved
// (#971).
func TestTheSpaceLeftIsKnownOnWindows(t *testing.T) {
	free, ok := FreeBytes(t.TempDir())
	if !ok || free <= 0 {
		t.Fatalf("free space %d, %v", free, ok)
	}
}
