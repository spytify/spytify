package place

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// A test runs from where go test builds it, in the temporary folder, as a
// program started from inside its zip does; what is said of it is no
// path.
func TestWhereTheProgramIs(t *testing.T) {
	f := Program()
	if os.Getenv("GOTMPDIR") == "" && f["exe.known"] != "temp" {
		t.Errorf("known folder %q, want temp: %v", f["exe.known"], f)
	}
	if f["exe.cloud"] == "" {
		t.Errorf("no cloud: %v", f)
	}
	switch runtime.GOOS {
	case "windows", "linux", "darwin":
		if f["exe.drive"] == "" {
			t.Errorf("no drive: %v", f)
		}
	}
	for k, v := range f {
		if !strings.HasPrefix(k, "exe.") || strings.ContainsAny(v, `/\`) {
			t.Errorf("%s = %q", k, v)
		}
	}
}

// Facts names its keys with the prefix it is given.
func TestFactsTakeTheirPrefix(t *testing.T) {
	f := map[string]string{}
	Facts(t.TempDir(), "output.", f)
	for _, k := range []string{"output.cloud", "output.known"} {
		if f[k] == "" {
			t.Errorf("no %s: %v", k, f)
		}
	}
	for k := range f {
		if !strings.HasPrefix(k, "output.") {
			t.Errorf("key %s", k)
		}
	}
}

// The deepest folder names where a path is, in any case, and a folder
// whose name starts the same is not it.
func TestKnownFolder(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "Users", "ada")
	folders := []namedFolder{{"Music", filepath.Join(home, "Music")}, {"home", home}}
	for path, want := range map[string]string{
		filepath.Join(home, "Music", "Spytify"):            "Music",
		filepath.Join(home, "Music"):                       "Music",
		strings.ToUpper(filepath.Join(home, "music", "x")): "Music",
		filepath.Join(home, "Musicals"):                    "home",
		filepath.Join(string(filepath.Separator), "mnt"):   "elsewhere",
	} {
		if got := knownFolder(path, folders); got != want {
			t.Errorf("%s in %q, want %q", path, got, want)
		}
	}
	root := string(filepath.Separator)
	if !inFolder(filepath.Join(root, "a"), root) {
		t.Error("a folder at the root is not in it")
	}
}

// A business's OneDrive names the business: only the provider leaves.
func TestCloudName(t *testing.T) {
	for in, want := range map[string]string{
		"OneDrive": "OneDrive", "OneDrive - Contoso Ltd": "OneDrive", "Dropbox": "Dropbox", "Box Drive": "Box",
		"Google Drive": "Google Drive", "GoogleDrive-ada@example.com": "Google Drive", "iCloudDrive": "iCloud",
		"Nextcloud": "Nextcloud", "pCloudDrive": "pCloud", "MEGA": "MEGA", "Contoso Sync": "other",
	} {
		if got := cloudName(in); got != want {
			t.Errorf("%q as %q, want %q", in, got, want)
		}
	}
}

func TestFirstUnder(t *testing.T) {
	root := filepath.Join(string(filepath.Separator), "Users", "ada")
	for path, want := range map[string]string{
		filepath.Join(root, "Dropbox", "Music"): "Dropbox",
		filepath.Join(root, "Dropbox"):          "Dropbox",
		root:                                    "",
		filepath.Join(string(filepath.Separator), "mnt"): "",
	} {
		if got := firstUnder(path, root); got != want {
			t.Errorf("%s: %q, want %q", path, got, want)
		}
	}
}

// A cloud's own folder in the home folder, such as ~/Dropbox, holds what
// is in it, or behind a link to it; a folder whose name only contains a
// cloud's does not.
func TestACloudFolderInTheHomeFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	in := filepath.Join(home, "Dropbox (Personal)", "Music", "Spytify")
	if err := os.MkdirAll(in, 0o755); err != nil {
		t.Fatal(err)
	}
	if got := homeCloud(in); got != "Dropbox" {
		t.Errorf("in ~/Dropbox: %q", got)
	}
	if got := homeCloud(filepath.Join(home, "Music", "My Dropbox songs")); got != "" {
		t.Errorf("in ~/Music: %q", got)
	}
	link := filepath.Join(home, "Spytify")
	if err := os.Symlink(in, link); err != nil {
		t.Skip("no symbolic links here:", err)
	}
	if got := homeCloud(link); got != "Dropbox" {
		t.Errorf("through a link: %q", got)
	}
}

func TestMusicFolder(t *testing.T) {
	home := filepath.Join(string(filepath.Separator), "home", "ada")
	for music, want := range map[string]string{
		filepath.Join(home, "Music"):             "home",
		filepath.Join(home, "Musique"):           "elsewhere",
		filepath.Join(home, "OneDrive", "Music"): "elsewhere",
	} {
		if got, _ := musicFolder([]namedFolder{{"Music", music}, {"home", home}}); got != want {
			t.Errorf("%s: %q, want %q", music, got, want)
		}
	}
	if got, _ := musicFolder([]namedFolder{{"home", home}}); got != "" {
		t.Errorf("no Music folder: %q", got)
	}
}
