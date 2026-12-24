package place

import (
	"path/filepath"
	"testing"

	"golang.org/x/sys/windows"
)

// A folder in the OneDrive folder that one of OneDrive's own variables
// names is on OneDrive, whichever variable names it: the personal one's, a
// business's, or the one both set. A folder beside it is not.
func TestAFolderInOneDriveIsOnOneDrive(t *testing.T) {
	vars := []string{"OneDrive", "OneDriveConsumer", "OneDriveCommercial"}
	for _, v := range vars {
		for _, other := range vars {
			t.Setenv(other, "")
		}
		root := t.TempDir()
		t.Setenv(v, root)
		if got := cloudOf(filepath.Join(root, "Music", "Spytify")); got != "OneDrive" {
			t.Errorf("in %%%s%%: %q, want OneDrive", v, got)
		}
		if got := cloudOf(t.TempDir()); got == "OneDrive" {
			t.Errorf("beside %%%s%%: %q", v, got)
		}
	}
}

// A folder in the Music folder, wherever Windows keeps it, is in Music:
// the former default output folder was in it.
func TestAFolderInMusicIsInMusic(t *testing.T) {
	music, err := windows.KnownFolderPath(windows.FOLDERID_Music, windows.KF_FLAG_DONT_VERIFY)
	if err != nil {
		t.Skip("Windows names no Music folder:", err)
	}
	f := map[string]string{}
	Facts(filepath.Join(music, "Spytify"), "output.", f)
	if f["output.known"] != "Music" {
		t.Errorf("known %q, want Music: %v", f["output.known"], f)
	}
}
