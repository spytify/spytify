package update

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"
)

// The programs of the folder are replaced while they run, as the app is
// while it updates itself.
func TestARunningProgramIsReplaced(t *testing.T) {
	if os.Getenv("SPYTIFY_TEST_SLEEP") != "" {
		time.Sleep(time.Minute)
		return
	}
	dir := t.TempDir()
	exe := filepath.Join(dir, "app.exe")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	in, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	out, err := os.Create(exe)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.Copy(out, in)
	in.Close()
	out.Close()
	if err != nil {
		t.Fatal(err)
	}
	c := exec.Command(exe, "-test.run", "TestARunningProgramIsReplaced")
	c.Env = append(os.Environ(), "SPYTIFY_TEST_SLEEP=1")
	if err := c.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { c.Process.Kill(); c.Wait(); Clean(dir) }()
	write(t, filepath.Join(dir, Folder, "new", "app.exe"), "new")
	if err := Swap(filepath.Join(dir, Folder, "new"), dir, filepath.Join(dir, Folder, "old")); err != nil {
		t.Fatal(err)
	}
	if read(exe) != "new" {
		t.Error("the running program's file was not replaced")
	}
}
