//go:build unix

package core

import (
	"errors"
	"syscall"
)

// noRoom tells a write the disk refused for want of space, or the user's
// quota.
func noRoom(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}
