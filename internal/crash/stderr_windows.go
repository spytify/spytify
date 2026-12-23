//go:build windows

package crash

import (
	"os"

	"golang.org/x/sys/windows"
)

// captured is the file CaptureStderr gave the runtime, kept so that the
// garbage collector never closes it.
//
//lint:ignore U1000 written only: holding the file is its use
var captured *os.File

// CaptureStderr has the runtime print to StderrOf(path) when the program
// has no stderr, as Spytify.exe opened from Explorer has none: a fatal
// error's message goes to stderr only (see Headline), and WithLost finds
// it there at the next launch. A console, a pipe or a file the program was
// given keeps it. Only the runtime looks the handle up at each write:
// os.Stderr, and the logs that write to it, keep the handle the program
// started with.
func CaptureStderr(path string) { capture(path, false) }

// CaptureUnreadStderr is CaptureStderr for spytifyd, which also takes a
// pipe over: the app that starts it reads its stderr only until it
// answers, and the pipe breaks when the app quits. A console or a file it
// was given keeps it. Its log still goes to the pipe.
func CaptureUnreadStderr(path string) { capture(path, true) }

// capture gives the runtime StderrOf(path) as its stderr, unless the
// program was given a console or a file, or a pipe with pipe false.
func capture(path string, pipe bool) {
	if h, err := windows.GetStdHandle(windows.STD_ERROR_HANDLE); err == nil && h != 0 && h != windows.InvalidHandle {
		var mode uint32
		switch t, _ := windows.GetFileType(h); {
		case t == windows.FILE_TYPE_PIPE && pipe:
		case t != windows.FILE_TYPE_CHAR || windows.GetConsoleMode(h, &mode) == nil:
			return
		}
		// A pipe taken over, or a character device that is no console:
		// the null device.
	}
	f, err := os.OpenFile(StderrOf(path), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return
	}
	if windows.SetStdHandle(windows.STD_ERROR_HANDLE, windows.Handle(f.Fd())) != nil {
		f.Close()
		return
	}
	captured = f
}
