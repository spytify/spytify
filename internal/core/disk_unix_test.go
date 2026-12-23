//go:build unix

package core

import "syscall"

// What a write to an open file on a disk with no room left gets: no space
// left on the device, or the user's quota spent.
var noRoomErrors = []error{syscall.ENOSPC, syscall.EDQUOT}
