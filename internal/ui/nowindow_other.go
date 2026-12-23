//go:build !windows && !linux

package ui

import "fyne.io/fyne/v2"

// noWindowHelp and tellUser are for Windows and Linux: on macOS opengl.Check
// finds nothing to tell.
const noWindowHelp = ""

func tellUser(fyne.App, string, string) {}
