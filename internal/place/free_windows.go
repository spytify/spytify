//go:build windows

package place

import "golang.org/x/sys/windows"

// FreeBytes is the space dir's disk has left for this user, its quota
// counted.
func FreeBytes(dir string) (int64, bool) {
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
