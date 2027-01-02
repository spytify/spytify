package core

import (
	"golang.org/x/sys/windows"
)

// What Windows answers a write to an open file on a disk with no room
// left: "There is not enough space on the disk." and "The disk is full."
var noRoomErrors = []error{windows.ERROR_DISK_FULL, windows.ERROR_HANDLE_DISK_FULL}
