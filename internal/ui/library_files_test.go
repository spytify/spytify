package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
)

// The tests of this file pin how the Library finds its files and moves one
// to the trash, as they work today, input by input.

// scanAudio lists the MP3, FLAC, M4A and WAV files under the folder, the
// extension's case aside, in the order the walk finds them, but for what a
// folder named .spytify holds, the recorder's own, at any depth.
func TestScanAudioListsTheAudioFilesOfTheFolder(t *testing.T) {
	root := t.TempDir()
	for name, data := range map[string]string{
		"a.mp3": "1", "b.FLAC": "22", "c.M4a": "333", "d.wav": "4444", "d.wav.json": "{}",
		"e.ogg": "", "f.txt": "", "g.mp3.part": "", "noext": "", ".hidden.mp3": "5",
		filepath.Join(".spytify", "rec.mp3"):         "",
		filepath.Join("sub", ".spytify", "x.flac"):   "",
		filepath.Join("sub", "i.mp3"):                "66",
		filepath.Join("other", ".Spytify", "y.mp3"):  "",
		filepath.Join("Live.flac", "j.mp3"):          "",
		filepath.Join("Artist", "Album", "k.flac"):   "777",
		filepath.Join("Artist", "Album", "k.flac.x"): "",
	} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got := scanAudio(root)
	var rels []string
	for _, f := range got {
		rels = append(rels, f.rel)
	}
	want := []string{
		".hidden.mp3",
		filepath.Join("Artist", "Album", "k.flac"),
		// today: a folder whose name ends in .flac is listed as a file (issue draft L3).
		"Live.flac",
		filepath.Join("Live.flac", "j.mp3"),
		"a.mp3", "b.FLAC", "c.M4a", "d.wav",
		// Only a folder named .spytify, case and all, is the recorder's.
		filepath.Join("other", ".Spytify", "y.mp3"),
		filepath.Join("sub", "i.mp3"),
	}
	if !slices.Equal(rels, want) {
		t.Fatalf("scanAudio lists %q, want %q", rels, want)
	}
	// A file's size and time are the ones on disk. Not a folder's time: on
	// Windows, the time in its parent's listing, which the walk reads, can
	// lag behind its own.
	for _, f := range got {
		info, err := os.Stat(f.path)
		if err != nil {
			t.Fatal(err)
		}
		if f.path != filepath.Join(root, f.rel) || (!info.IsDir() && (!f.modTime.Equal(info.ModTime()) || f.size != info.Size())) {
			t.Errorf("%s: %+v, on disk %d bytes at %v", f.rel, f, info.Size(), info.ModTime())
		}
	}

	// No folder, a folder gone, a folder with no audio: nothing.
	empty := t.TempDir()
	if err := os.WriteFile(filepath.Join(empty, "notes.txt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"", filepath.Join(root, "gone"), empty} {
		if got := scanAudio(dir); got != nil {
			t.Errorf("scanAudio(%q) = %+v", dir, got)
		}
	}
	// A file for a folder is listed when it is audio, as ".".
	if got := scanAudio(filepath.Join(root, "a.mp3")); len(got) != 1 || got[0].rel != "." || got[0].size != 1 {
		t.Errorf("an MP3 for a folder: %+v", got)
	}
	if got := scanAudio(filepath.Join(root, "f.txt")); got != nil {
		t.Errorf("a text file for a folder: %+v", got)
	}
}

// The trash moves the file, and the .json beside it for a WAV only, the
// extension's case aside. The row goes once the file left its path, with
// no word unless the trash failed for another reason than the file being
// gone already; a file still there keeps its row.
func TestTheTrashTakesARowOutOnceItsFileIsGone(t *testing.T) {
	refused := errors.New("its drive has no trash folder")
	for _, c := range []struct {
		name   string
		files  []string
		trash  string
		gone   bool             // the file is gone before the trash
		fail   map[string]error // what the trash answers for a file, by name
		stay   bool             // the trash answers nil and leaves the file
		after  bool             // the trash moves the file, then fails
		moved  []string
		dialog bool
		rows   []string
	}{
		{name: "a WAV and its .json", files: []string{"A - B.wav", "A - B.wav.json"}, trash: "A - B.wav",
			moved: []string{"A - B.wav", "A - B.wav.json"}, rows: []string{"C - D.flac"}},
		{name: "a WAV alone", files: []string{"A - B.wav"}, trash: "A - B.wav",
			moved: []string{"A - B.wav"}, rows: []string{"C - D.flac"}},
		{name: "a WAV in capitals and its .json", files: []string{"A - B.WAV", "A - B.WAV.json"}, trash: "A - B.WAV",
			moved: []string{"A - B.WAV", "A - B.WAV.json"}, rows: []string{"C - D.flac"}},
		{name: "a FLAC with a .json beside it", files: []string{"A - B.flac", "A - B.flac.json"}, trash: "A - B.flac",
			moved: []string{"A - B.flac"}, rows: []string{"C - D.flac"}},
		{name: "a trash that refuses", files: []string{"A - B.flac"}, trash: "A - B.flac",
			fail: map[string]error{"A - B.flac": refused}, dialog: true, rows: []string{"A - B.flac", "C - D.flac"}},
		{name: "a file gone already", files: []string{"A - B.flac"}, trash: "A - B.flac", gone: true,
			rows: []string{"C - D.flac"}},
		{name: "a trash that refuses the .json", files: []string{"A - B.wav", "A - B.wav.json"}, trash: "A - B.wav",
			fail: map[string]error{"A - B.wav.json": refused}, moved: []string{"A - B.wav"}, dialog: true, rows: []string{"C - D.flac"}},
		{name: "a trash that leaves the file", files: []string{"A - B.flac"}, trash: "A - B.flac", stay: true,
			rows: []string{"A - B.flac", "C - D.flac"}},
		{name: "a trash that fails once it moved the file", files: []string{"A - B.flac"}, trash: "A - B.flac", after: true,
			moved: []string{"A - B.flac"}, dialog: true, rows: []string{"C - D.flac"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{"C - D.flac": ""}
			for _, name := range c.files {
				files[name] = ""
			}
			a, lib, dir, _ := libraryOf(t, files, slices.Concat(c.files, []string{"C - D.flac"})...)
			bin := t.TempDir()
			var moved []string
			real := moveToTrash
			t.Cleanup(func() { moveToTrash = real })
			moveToTrash = func(path string) error {
				if _, err := os.Lstat(path); err != nil {
					return err
				}
				if err := c.fail[filepath.Base(path)]; err != nil {
					return err
				}
				if c.stay {
					return nil
				}
				moved = append(moved, filepath.Base(path))
				if err := os.Rename(path, filepath.Join(bin, filepath.Base(path))); err != nil {
					return err
				}
				if c.after {
					return refused
				}
				return nil
			}
			i := slices.IndexFunc(lib.all, func(f libraryFile) bool { return f.rel == c.trash })
			if i < 0 {
				t.Fatalf("no %s in %+v", c.trash, lib.all)
			}
			if c.gone {
				if err := os.Remove(filepath.Join(dir, c.trash)); err != nil {
					t.Fatal(err)
				}
			}
			lib.trash(lib.all[i])
			if !slices.Equal(moved, c.moved) {
				t.Errorf("moved %q, want %q", moved, c.moved)
			}
			top := a.win.Canvas().Overlays().Top()
			if shown := top != nil; shown != c.dialog {
				t.Errorf("a dialog shows: %v, want %v", shown, c.dialog)
			} else if shown && !contains(texts(top), "no trash folder") {
				t.Errorf("the dialog says %q", texts(top))
			}
			if got := rowNames(lib); !slices.Equal(got, c.rows) {
				t.Errorf("rows %q, want %q", got, c.rows)
			}
		})
	}
}

// Out of tests, the file is moved off the toolkit's goroutine, and the row
// goes when fyne.Do runs the end there.
func TestTheTrashMovesTheFileOffTheToolkitsGoroutine(t *testing.T) {
	// WAV files: the Library loads no cover for them, which would call
	// fyne.Do too.
	order := []string{"A - B.wav", "C - D.wav"}
	a, lib, dir, _ := libraryOf(t, map[string]string{order[0]: "", order[1]: ""}, order...)
	bin := t.TempDir()
	real := moveToTrash
	t.Cleanup(func() { moveToTrash = real })
	moveToTrash = func(path string) error { return os.Rename(path, filepath.Join(bin, filepath.Base(path))) }
	calls := make(chan func(), 1)
	fyne.SetCurrentApp(queuedApp{a.fa, queuedDriver{a.fa.Driver(), calls}})
	defer fyne.SetCurrentApp(a.fa)
	a.opts.ManualRender = false
	lib.trash(lib.all[slices.IndexFunc(lib.all, func(f libraryFile) bool { return f.rel == order[0] })])
	a.opts.ManualRender = true
	var done func()
	select {
	case done = <-calls:
	case <-time.After(10 * time.Second):
		t.Fatal("the trash never came back")
	}
	fyne.SetCurrentApp(a.fa)
	if _, err := os.Lstat(filepath.Join(dir, order[0])); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("the file is still there: %v", err)
	}
	if got := rowNames(lib); !slices.Equal(got, order) {
		t.Fatalf("the row went before fyne.Do: %q", got)
	}
	done()
	if got := rowNames(lib); !slices.Equal(got, order[1:]) {
		t.Errorf("rows %q, want %q", got, order[1:])
	}
}
