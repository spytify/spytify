//go:build !windows

package update

import "context"

// Possible says whether this copy can update itself: only on Windows. The
// Linux packages are the system's to update, and the macOS app is replaced
// from its disk image.
func Possible() bool { return false }

// Run does nothing here.
func Run(context.Context, string, string, func() error) error { return nil }
