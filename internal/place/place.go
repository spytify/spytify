// Package place says where a folder is, never its path: the kind of
// drive and its file system, the cloud that syncs it, and the user's
// folder it is in. The bug tracker gets it, to tell an unplugged drive
// from a cloud folder or one the system protects. It also says how much
// room the folder's disk has left, for the recorder and the window app
// alike. Each system answers in its own file.
package place

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// Facts adds where dir is to facts, under prefix: prefix+"drive", the
// kind of drive, prefix+"fs", its file system, prefix+"cloud", the cloud
// that syncs it, and prefix+"known", the user's folder it is in.
func Facts(dir, prefix string, facts map[string]string) {
	add(dir, prefix, knownFolders(), facts)
}

func add(dir, prefix string, folders []namedFolder, facts map[string]string) {
	drive, fs := volumeOf(dir)
	if drive != "" {
		facts[prefix+"drive"] = drive
	}
	if fs != "" {
		facts[prefix+"fs"] = fs
	}
	facts[prefix+"cloud"] = cloudOf(dir)
	facts[prefix+"known"] = knownFolder(dir, folders)
}

// Music says whether the Music folder is ~/Music, where the former
// default output folder went, or elsewhere (moved, or named in the
// system's language), and which cloud syncs it; nothing when the system
// does not say.
func Music() (where, cloud string) {
	return musicFolder(knownFolders())
}

// Program is where the running program is, under "exe.": as Facts says,
// its known folder "temp" when it runs from the temporary folder, where
// Windows' Explorer unpacks a program started from inside its zip. It is
// read once, and is nil when the system does not say where the program
// is.
var Program = sync.OnceValue(func() map[string]string {
	exe, err := os.Executable()
	if err != nil {
		return nil
	}
	// Where the file is, which Windows reads the program back from.
	if p, err := filepath.EvalSymlinks(exe); err == nil {
		exe = p
	}
	facts := map[string]string{}
	add(filepath.Dir(exe), "exe.", append(knownFolders(), namedFolder{"temp", tempDir()}), facts)
	return facts
})

// tempDir is the temporary folder, its links followed: macOS's /var is
// one, and Windows may name it in 8.3 form.
func tempDir() string {
	tmp := os.TempDir()
	if p, err := filepath.EvalSymlinks(tmp); err == nil {
		return p
	}
	return tmp
}

// namedFolder is a folder the system names, such as Music.
type namedFolder struct{ name, path string }

// knownFolder names the folder dir is in, the deepest of folders, or
// "elsewhere".
func knownFolder(dir string, folders []namedFolder) string {
	name, longest := "elsewhere", -1
	for _, f := range folders {
		if f.path != "" && inFolder(dir, f.path) && len(f.path) > longest {
			name, longest = f.name, len(f.path)
		}
	}
	return name
}

// musicFolder says whether the Music folder of folders is the home
// folder's Music, and which cloud syncs it (Music).
func musicFolder(folders []namedFolder) (where, cloud string) {
	var music, home string
	for _, f := range folders {
		switch f.name {
		case "Music":
			music = f.path
		case "home":
			home = f.path
		}
	}
	if music == "" || home == "" {
		return "", ""
	}
	where = "elsewhere"
	if samePath(music, filepath.Join(home, "Music")) {
		where = "home"
	}
	return where, cloudOf(music)
}

// inFolder says whether path is folder or inside it, in any case: Windows
// paths come in any.
func inFolder(path, folder string) bool {
	path, folder = filepath.Clean(path), filepath.Clean(folder)
	if strings.EqualFold(path, folder) {
		return true
	}
	if !strings.HasSuffix(folder, string(filepath.Separator)) {
		folder += string(filepath.Separator)
	}
	return len(path) > len(folder) && strings.EqualFold(path[:len(folder)], folder)
}

func samePath(a, b string) bool {
	return strings.EqualFold(filepath.Clean(a), filepath.Clean(b))
}

// firstUnder is the name of the folder of root that path is in, or "".
func firstUnder(path, root string) string {
	if !inFolder(path, root) || samePath(path, root) {
		return ""
	}
	rest := strings.TrimLeft(filepath.Clean(path)[len(filepath.Clean(root)):], string(filepath.Separator))
	name, _, _ := strings.Cut(rest, string(filepath.Separator))
	return name
}

// clouds are the cloud services told apart, as their names and folders
// start; any other is "other".
var clouds = []struct{ key, name string }{
	{"onedrive", "OneDrive"}, {"dropbox", "Dropbox"}, {"google", "Google Drive"}, {"icloud", "iCloud"},
	{"nextcloud", "Nextcloud"}, {"pcloud", "pCloud"}, {"mega", "MEGA"}, {"box", "Box"},
}

// cloudName is a cloud provider's name as the bug tracker gets it: a
// business's OneDrive, or a Google account, can name someone.
func cloudName(provider string) string {
	p := strings.ToLower(provider)
	for _, c := range clouds {
		if strings.Contains(p, c.key) {
			return c.name
		}
	}
	return "other"
}

// homeCloud names the cloud whose folder in the home folder holds dir,
// such as ~/Dropbox, directly or through a link, or says "".
func homeCloud(dir string) string {
	for _, home := range homes() {
		for _, p := range []string{dir, resolved(dir)} {
			name := strings.ToLower(firstUnder(p, home))
			for _, c := range clouds {
				if strings.HasPrefix(name, c.key) {
					return c.name
				}
			}
		}
	}
	return ""
}

// homes is the home folder, and where its links lead when elsewhere.
func homes() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	out := []string{home}
	if real, err := filepath.EvalSymlinks(home); err == nil && !samePath(real, home) {
		out = append(out, real)
	}
	return out
}

// existingFolder is dir, or its closest parent that exists.
func existingFolder(dir string) string {
	for {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return dir
		}
		dir = parent
	}
}

// resolved is the closest folder of dir that exists, its links followed:
// where the files really go.
func resolved(dir string) string {
	at := existingFolder(dir)
	if real, err := filepath.EvalSymlinks(at); err == nil {
		return real
	}
	return at
}
