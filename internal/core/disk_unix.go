//go:build unix

package core

import (
	"errors"
	"syscall"
)

// minFreeBytes is the free space below which a new track is not started.
const minFreeBytes = 256 << 20

func freeBytes(dir string) (int64, bool) {
	var st syscall.Statfs_t
	if err := syscall.Statfs(dir, &st); err != nil {
		return 0, false
	}
	return int64(st.Bavail) * int64(st.Bsize), true
}

// noRoom tells a write the disk refused for want of space, or the user's
// quota.
func noRoom(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
