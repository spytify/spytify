//go:build windows

package core

import (
	"errors"

	"golang.org/x/sys/windows"
)

// minFreeBytes is the free space below which a new track is not started.
const minFreeBytes = 256 << 20

// freeBytes is the space dir's disk has left for this user, its quota
// counted.
func freeBytes(dir string) (int64, bool) {
	p, err := windows.UTF16PtrFromString(dir)
	if err != nil {
		return 0, false
	}
	var avail, total, free uint64
	if windows.GetDiskFreeSpaceEx(p, &avail, &total, &free) != nil {
		return 0, false
	}
	return int64(avail), true
}

// noRoom tells a write the disk refused for want of space.
func noRoom(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
