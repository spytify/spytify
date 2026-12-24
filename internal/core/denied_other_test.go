//go:build !windows

package core

import (
	"os"
	"testing"
)

// denyWrites makes dir refuse new files to the test's user, access denied,
// as Windows' ransomware protection refuses them in a folder it holds,
// until the test ends.
func denyWrites(t *testing.T, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		return err
	}
	t.Cleanup(func() { os.Chmod(dir, 0o755) })
	return nil
}
