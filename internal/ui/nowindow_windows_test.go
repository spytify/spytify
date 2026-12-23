package ui

import "fyne.io/fyne/v2"

// On Windows, tell shows a message box on the screen of whoever runs the
// tests, and the test waits until they press OK. A test that reaches it
// without tellings panics instead.
func init() {
	tell = func(_ fyne.App, title, text string) {
		panic("a test showed a message box, " + title + ": " + text + "; replace tell with tellings")
	}
}
