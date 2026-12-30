package ui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spytify/spytify/internal/encode"
)

// cover is a file's art: the picture embedded in it, none while it loads.
// The Library shows what the files hold, and a WAV has no tag block to hold
// a cover: the cover_url of its .json is the player's, not the file's.
func (l *libraryScreen) cover(f libraryFile) thumbs {
	if strings.EqualFold(filepath.Ext(f.path), ".wav") {
		return thumbs{}
	}
	// ffmpeg is looked for by the loader, off the toolkit's goroutine: the
	// search runs ffmpeg -version, which an antivirus can hold for seconds
	// the first time on Windows (#841). Without one, the thumbnails on disk
	// still show.
	read := l.readCover
	if read == nil && l.ffFound.Load() && l.ff == nil && l.disk.dir == "" {
		return thumbs{}
	}
	path, key, disk := f.path, f.key(), l.disk
	return l.covers.load(key, func(ctx context.Context) ([]byte, error) {
		if data, ok := disk.read(key); ok {
			if len(data) == 0 {
				return nil, encode.ErrNoCover
			}
			return data, nil
		}
		if read == nil {
			ff := l.ffmpeg()
			if ff == nil {
				return nil, errNoFFmpeg
			}
			read = ff.Cover
		}
		data, err := read(ctx, path)
		switch {
		case errors.Is(err, encode.ErrNoCover):
			disk.write(key, nil)
		case err == nil:
			// The thumbnail alone is kept: a cover can weigh megabytes.
			if row, err := rowPNG(data); err == nil {
				disk.write(key, row)
				return row, nil
			}
		}
		return data, err
	})
}

var errNoFFmpeg = errors.New("no ffmpeg")

// findFFmpeg finds ffmpeg; tests replace it.
var findFFmpeg = encode.Find

// ffmpeg reads the files' covers and tags; nil without one. Finding it
// runs ffmpeg: never call it on the toolkit's goroutine.
func (l *libraryScreen) ffmpeg() *encode.FFmpeg {
	l.ffOnce.Do(func() {
		name := os.Getenv("SPYTIFY_FFMPEG")
		if name == "" {
			name = "ffmpeg"
		}
		l.ff, _ = findFFmpeg(name)
		l.ffFound.Store(true)
	})
	return l.ff
}

// key tells a file's versions apart: one written again has another.
func (f libraryFile) key() string {
	return fmt.Sprintf("%s\x00%d\x00%d", f.path, f.size, f.modTime.UnixNano())
}
