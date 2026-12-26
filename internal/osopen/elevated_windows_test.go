package osopen

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// A file that is not the expected one never reaches Windows' prompt.
func TestAChangedFileIsNotElevated(t *testing.T) {
	f := filepath.Join(t.TempDir(), "setup.exe")
	if err := os.WriteFile(f, []byte("abd"), 0o600); err != nil {
		t.Fatal(err)
	}
	const abc = "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad"
	if err := Elevated(f, abc, "", true); !errors.Is(err, ErrChanged) {
		t.Errorf("got %v, want ErrChanged", err)
	}
}
