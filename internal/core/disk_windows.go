//go:build windows

package core

import (
	"errors"

	"golang.org/x/sys/windows"
)

// noRoom tells a write the disk refused for want of space.
func noRoom(err error) bool {
	return errors.Is(err, windows.ERROR_DISK_FULL) || errors.Is(err, windows.ERROR_HANDLE_DISK_FULL)
}
