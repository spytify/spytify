package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/encode"
)

// Scrolling the Library down past the Record screen's 60 covers, within
// maxRowCovers, and back reads each file's cover once: ffmpeg starts once
// per file, not again for a row that comes back. The Library keeps a row's
// thumbnail alone, not the live card's two.
func TestScrollingTheLibraryBackAndForthReadsEachCoverOnce(t *testing.T) {
	// Between 60 and maxRowCovers: on the Record screen's cache, 58 covers
	// are read again. Few files and a picture twice the row thumbnail keep
	// the test under a few seconds: internal/ui is close to CI's 20 minutes
	// under -race.
	const files = 90
	dir := t.TempDir()
	for i := range files {
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("Artist - Song %03d.mp3", i)), nil, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4*rowCover, 4*rowCover)), nil); err != nil {
		t.Fatal(err)
	}
	// The test reads the covers: no ffmpeg before it does.
	t.Setenv("SPYTIFY_FFMPEG", filepath.Join(dir, "none"))
	values := defaults()
	values["output.dir"] = dir
	a, _ := connectedTestApp(t, values)
	lib := a.screens[tabLibrary].(*libraryScreen)
	// Set before the first draw: the rows it shows load their covers too.
	var mu sync.Mutex
	runs := map[string]int{}
	lib.readCover = func(_ context.Context, path string) ([]byte, error) {
		mu.Lock()
		runs[filepath.Base(path)]++
		mu.Unlock()
		return picture.Bytes(), nil
	}
	a.showTab(tabLibrary)
	a.render()
	if len(lib.shown) != files {
		t.Fatalf("%d files listed", len(lib.shown))
	}
	settle := func() {
		t.Helper()
		eventually(t, "the covers never loaded", func() bool {
			lib.covers.mu.Lock()
			defer lib.covers.mu.Unlock()
			return len(lib.covers.pending) == 0
		})
	}
	scroll := func(ids ...int) {
		t.Helper()
		for _, id := range ids {
			lib.list.ScrollTo(id)
			settle()
		}
	}
	var down, up []int
	for id := 0; id < files; id += 4 {
		down = append(down, id)
		up = append([]int{id}, up...)
	}
	scroll(down...)
	scroll(up...)
	scroll(down...)
	mu.Lock()
	defer mu.Unlock()
	if len(runs) < files/2 {
		t.Fatalf("the scroll read %d covers of %d files", len(runs), files)
	}
	for name, n := range runs {
		if n != 1 {
			t.Errorf("%s: its cover was read %d times", name, n)
		}
	}
	got := lib.cover(lib.shown[0])
	if got.row == nil || got.row.Bounds().Dx() != 2*rowCover {
		t.Fatalf("the first row's cover is %v", got.row)
	}
	if got.live != nil || got.glow != nil {
		t.Error("the Library keeps the live card's pictures too")
	}
}

// A Library row shows the same picture as before, made without the live
// card's sizes.
func TestARowThumbnailIsTheRowOfTheFullSet(t *testing.T) {
	src := image.NewNRGBA(image.Rect(0, 0, 900, 600))
	for i := range src.Pix {
		src.Pix[i] = uint8(i * 7)
	}
	var data bytes.Buffer
	if err := jpeg.Encode(&data, src, nil); err != nil {
		t.Fatal(err)
	}
	full, err := newThumbs(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	row, err := newRowThumbs(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	a, b := full.row.(*image.NRGBA), row.row.(*image.NRGBA)
	if a.Rect != b.Rect || !bytes.Equal(a.Pix, b.Pix) {
		t.Fatalf("the row's thumbnail changed: %v vs %v", a.Rect, b.Rect)
	}
	if row.live != nil || row.glow != nil {
		t.Error("the row thumbnail made the live card's pictures")
	}
}

// A file's key is its path, size and time, NUL between them: a file written
// again, of another size or time, has another; where it shows does not
// count.
func TestALibraryFileKeyIsItsPathSizeAndTime(t *testing.T) {
	at := time.Unix(1767052800, 5)
	path := filepath.Join("Music", "A - B.flac")
	f := libraryFile{path: path, rel: "A - B.flac", size: 1234, modTime: at}
	if got, want := f.key(), path+"\x001234\x001767052800000000005"; got != want {
		t.Errorf("key %q, want %q", got, want)
	}
	for _, g := range []libraryFile{
		{path: path, size: 1235, modTime: at},
		{path: path, size: 1234, modTime: at.Add(time.Nanosecond)},
		{path: path + "x", size: 1234, modTime: at},
	} {
		if g.key() == f.key() {
			t.Errorf("%+v has the key of %+v", g, f)
		}
	}
	if g := (libraryFile{path: path, rel: "other", size: 1234, modTime: at}); g.key() != f.key() {
		t.Errorf("another rel changed the key: %q", g.key())
	}
}

// ffmpeg is looked for once, by the name SPYTIFY_FFMPEG gives, "ffmpeg"
// without one; what the search found, nil for nothing, is kept.
func TestTheLibraryLooksForFFmpegOnce(t *testing.T) {
	found := &encode.FFmpeg{Path: "found"}
	for _, c := range []struct {
		env  string
		ff   *encode.FFmpeg
		err  error
		name string
	}{
		{"", found, nil, "ffmpeg"},
		{filepath.Join("tools", "ffmpeg.exe"), found, nil, filepath.Join("tools", "ffmpeg.exe")},
		{"", nil, errors.New("ffmpeg not found"), "ffmpeg"},
	} {
		t.Setenv("SPYTIFY_FFMPEG", c.env)
		var names []string
		defer func(f func(string) (*encode.FFmpeg, error)) { findFFmpeg = f }(findFFmpeg)
		findFFmpeg = func(name string) (*encode.FFmpeg, error) {
			names = append(names, name)
			return c.ff, c.err
		}
		l := &libraryScreen{}
		if l.ffFound.Load() {
			t.Fatal("ffmpeg looked for before the first call")
		}
		if got := l.ffmpeg(); got != c.ff {
			t.Errorf("SPYTIFY_FFMPEG=%q: ffmpeg() = %v, want %v", c.env, got, c.ff)
		}
		if got := l.ffmpeg(); got != c.ff || !l.ffFound.Load() || !slices.Equal(names, []string{c.name}) {
			t.Errorf("SPYTIFY_FFMPEG=%q: again %v, found %v, looked for %q, want %q once", c.env, got, l.ffFound.Load(), names, c.name)
		}
	}
	if errNoFFmpeg.Error() != "no ffmpeg" {
		t.Errorf("errNoFFmpeg says %q", errNoFFmpeg)
	}
}

// A Library file's cover: none for a WAV, nor without ffmpeg and with no
// thumbnails on disk, both at once; else the thumbnail kept on disk, empty
// for a file with no cover, else the picture read from the file, whose row
// thumbnail is kept on disk. A read that fails otherwise keeps nothing on
// disk, so the next launch reads it again.
func TestTheLibraryCoverOfAFile(t *testing.T) {
	var picture bytes.Buffer
	if err := jpeg.Encode(&picture, image.NewRGBA(image.Rect(0, 0, 4*rowCover, 4*rowCover)), nil); err != nil {
		t.Fatal(err)
	}
	thumb, err := rowPNG(picture.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	const (
		none  = "none"  // no thumbnail on disk
		empty = "empty" // an empty one: no cover
		png   = "png"   // the row thumbnail
	)
	f := libraryFile{path: filepath.Join("Music", "A - B.flac"), size: 3, modTime: time.Unix(1767052800, 0)}
	for _, c := range []struct {
		name string
		path string
		disk bool   // thumbnails on disk
		kept string // the thumbnail on disk before
		// read is what the file's picture reads as; nil leaves it to ffmpeg,
		// whose search found ff, or nothing.
		read   func() ([]byte, error)
		looked bool // ffmpeg was looked for already
		ff     *encode.FFmpeg
		load   bool // a load starts
		reads  int
		row    bool
		after  string // the thumbnail on disk after
	}{
		{name: "a WAV", path: "A - B.wav", disk: true, read: func() ([]byte, error) { return picture.Bytes(), nil }, after: none},
		{name: "a WAV in capitals", path: "A - B.WAV", disk: true, read: func() ([]byte, error) { return picture.Bytes(), nil }, after: none},
		{name: "no ffmpeg, no thumbnails on disk", looked: true, after: none},
		{name: "no ffmpeg, none kept", disk: true, looked: true, load: true, after: none},
		{name: "no ffmpeg, one kept", disk: true, kept: png, looked: true, load: true, row: true, after: png},
		{name: "ffmpeg not looked for yet, not found", disk: true, load: true, after: none},
		// An FFmpeg whose program is not there fails to start: nothing runs.
		{name: "ffmpeg found, its read fails", disk: true, ff: &encode.FFmpeg{Path: filepath.Join(t.TempDir(), "none.exe")}, load: true, after: none},
		{name: "an empty thumbnail kept", disk: true, kept: empty, read: func() ([]byte, error) { return picture.Bytes(), nil }, load: true, after: empty},
		{name: "a thumbnail kept", disk: true, kept: png, read: func() ([]byte, error) { return nil, errors.New("read") }, load: true, row: true, after: png},
		{name: "no cover in the file", disk: true, read: func() ([]byte, error) { return nil, encode.ErrNoCover }, load: true, reads: 1, after: empty},
		{name: "a cover", disk: true, read: func() ([]byte, error) { return picture.Bytes(), nil }, load: true, reads: 1, row: true, after: png},
		{name: "a cover, no thumbnails on disk", read: func() ([]byte, error) { return picture.Bytes(), nil }, load: true, reads: 1, row: true, after: none},
		{name: "a picture that does not decode", disk: true, read: func() ([]byte, error) { return []byte("not a picture"), nil }, load: true, reads: 1, after: none},
		{name: "a read that fails", disk: true, read: func() ([]byte, error) { return nil, errors.New("exit status 1") }, load: true, reads: 1, after: none},
	} {
		t.Run(c.name, func(t *testing.T) {
			defer func(f func(string) (*encode.FFmpeg, error)) { findFFmpeg = f }(findFFmpeg)
			findFFmpeg = func(string) (*encode.FFmpeg, error) {
				if c.ff == nil {
					return nil, errors.New("ffmpeg not found")
				}
				return c.ff, nil
			}
			loaded := make(chan struct{}, 4)
			l := &libraryScreen{covers: newRowCovers(func() { loaded <- struct{}{} })}
			if c.disk {
				l.disk = thumbCache{dir: t.TempDir()}
			}
			var reads atomic.Int32
			if c.read != nil {
				l.readCover = func(context.Context, string) ([]byte, error) {
					reads.Add(1)
					return c.read()
				}
			}
			if c.looked {
				l.ffmpeg()
			}
			file := f
			if c.path != "" {
				file.path = filepath.Join("Music", c.path)
			}
			key := file.key()
			switch c.kept {
			case empty:
				l.disk.write(key, nil)
			case png:
				l.disk.write(key, thumb)
			}
			if got := l.cover(file); got.row != nil {
				t.Fatal("a cover before its load")
			}
			if c.load {
				select {
				case <-loaded:
				case <-time.After(10 * time.Second):
					t.Fatal("the cover never loaded")
				}
			}
			if n := l.covers.loads(); n != map[bool]int{true: 1}[c.load] {
				t.Errorf("%d loads, want a load %v", n, c.load)
			}
			got := l.cover(file)
			if (got.row != nil) != c.row {
				t.Errorf("a row picture %v, want %v", got.row != nil, c.row)
			} else if c.row && got.row.Bounds().Dx() != 2*rowCover {
				t.Errorf("the row picture is %v", got.row.Bounds())
			}
			if int(reads.Load()) != c.reads {
				t.Errorf("the file read %d times, want %d", reads.Load(), c.reads)
			}
			after := none
			if c.disk {
				if data, err := os.ReadFile(l.disk.path(key)); err == nil {
					after = map[bool]string{true: empty, false: png}[len(data) == 0]
					if after == png && !bytes.Equal(data, thumb) {
						t.Error("the thumbnail on disk is another picture")
					}
				}
			}
			if after != c.after {
				t.Errorf("on disk after: %s, want %s", after, c.after)
			}
			if c.load && !l.ffFound.Load() && c.read == nil {
				t.Error("ffmpeg was never looked for")
			}
		})
	}
}
