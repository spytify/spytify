package ui

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"fyne.io/fyne/v2"
)

func (l *libraryScreen) scan() {
	dir := l.folder
	if l.app.opts.ManualRender {
		l.all = scanAudio(dir)
		l.filter()
		return
	}
	go func() {
		files := scanAudio(dir)
		fyne.Do(func() {
			// The output folder changed while this one was read: the read
			// of the new one fills the list.
			if dir != l.folder {
				return
			}
			l.all = files
			l.filter()
		})
	}()
}

func scanAudio(root string) []libraryFile {
	var out []libraryFile
	if root == "" {
		return nil
	}
	_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		// A folder is walked, never listed, even one whose name ends in an
		// audio extension; the recorder's own, .spytify, is not walked.
		if d.IsDir() {
			if d.Name() == ".spytify" {
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(path)) {
		case ".mp3", ".flac", ".m4a", ".wav":
		default:
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		out = append(out, libraryFile{path: path, rel: rel, size: info.Size(), modTime: info.ModTime()})
		return nil
	})
	return out
}

// trash moves f to the system's trash, and the .json the recorder writes
// beside a WAV file with it, then takes f off the list. It asks nothing
// first: the trash gives a file back, and a question each time would slow
// down clearing a handful of partial takes. The recorder's index of the
// tracks it saved needs no word: a track whose file left its path counts as
// not recorded, unless another file has its name, so it records again.
func (l *libraryScreen) trash(f libraryFile) {
	move := func() error {
		if err := moveToTrash(f.path); err != nil {
			return err
		}
		side := f.path + ".json"
		if _, err := os.Lstat(side); err != nil || !strings.EqualFold(filepath.Ext(f.path), ".wav") {
			return nil
		}
		return moveToTrash(side)
	}
	done := func(err error) {
		// A file gone already, by a double click or from another program,
		// leaves the list without a word.
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			showError(l.app.win, err)
		}
		if _, err := os.Lstat(f.path); err == nil {
			return
		}
		l.all = slices.DeleteFunc(l.all, func(g libraryFile) bool { return g.path == f.path })
		l.filter()
	}
	if l.app.opts.ManualRender {
		done(move())
		return
	}
	go func() {
		err := move()
		fyne.Do(func() { done(err) })
	}()
}
