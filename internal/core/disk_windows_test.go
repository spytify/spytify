package core

import (
	"testing"

	"golang.org/x/sys/windows"
)

// What Windows answers a write to an open file on a disk with no room
// left: "There is not enough space on the disk." and "The disk is full."
var noRoomErrors = []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL}

// Windows says how much space a folder's disk has left, so that, as on
// Linux and macOS, no track starts with too little of it to be saved
// (#971).
func TestTheSpaceLeftIsKnownOnWindows(t *testing.T) {
	free, ok := freeBytes(t.TempDir())
	if !ok || free <= 0 {
		t.Fatalf("free space %d, %v", free, ok)
	}
}
