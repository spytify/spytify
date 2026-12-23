package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/openfiles"
	"github.com/spytify/spytify/pkg/proto"
)

// playlistDir is the output folder's folder of session playlists.
const playlistDir = "Playlists"

// playlist writes a session's tracks to an .m3u8 in the output folder's
// Playlists, in the order they played (output.playlist). It follows the
// core's events: a track takes its place as it starts, and goes in once
// its file is known, the one saved, the one a track already recorded has,
// or the one track.keep saves after all. The file is written again after
// each, so a quit or a crash keeps what is done. Every session has one,
// written only while on says so: turned on mid-session, it has the tracks
// saved before too.
type playlist struct {
	out   func() string
	start time.Time
	on    func() bool
	log   *Logger
	// rename puts the playlist's new file in place of the last.
	rename func(from, to string) error
	// names are the files the core's playlists took; nil looks at the
	// disk only.
	names *playlistNames
	// session is the ID of the session the playlist is for, which its
	// takes' IDs begin with: it follows the core's events after the next
	// session began, whose tracks are not its own. "" takes every track.
	session string

	mu sync.Mutex
	// pending is the text to write next; the writer takes it off its own
	// goroutine, so a rename tried again while a virus scanner or a cloud
	// drive holds the file never holds up the session or the finisher, whose
	// events call observe. Only the latest text is kept.
	pending *pendingWrite
	writing bool
	idle    *sync.Cond
	// root is the output folder as the file is named; tracks saved in
	// another after a change are listed by their full path.
	root   string
	path   string
	tracks []*listed
	byID   map[string]*listed
}

// listed is a track of the playlist: its file once known, or the take of
// this session whose file it waits for. out is a track skipped, which
// track.keep can still save.
type listed struct {
	id   string
	name string
	ms   int64
	path string
	of   string
	out  bool
}

func newPlaylist(out func() string, start time.Time, on func() bool, log *Logger) *playlist {
	p := &playlist{out: out, start: start, on: on, log: log, byID: map[string]*listed{}}
	// A virus scanner or a cloud drive holds a file just written for a
	// moment: the rename is tried again, as a track's is.
	p.rename = func(from, to string) error { return openfiles.Rename(from, to, log.Infof) }
	p.idle = sync.NewCond(&p.mu)
	return p
}

// observe takes in an event the core sends.
func (p *playlist) observe(payload any) {
	p.mu.Lock()
	defer p.mu.Unlock()
	switch e := payload.(type) {
	case proto.TrackStartedEvent:
		if p.byID[e.ID] != nil || (p.session != "" && !strings.HasPrefix(e.ID, p.session+"-")) {
			return
		}
		name := e.Title
		if e.Artist != "" {
			name = e.Artist + " - " + e.Title
		}
		l := &listed{id: e.ID, name: name, ms: e.LengthMs}
		p.tracks = append(p.tracks, l)
		p.byID[e.ID] = l
	case proto.TrackFinishedEvent:
		l := p.byID[e.ID]
		if l == nil {
			return
		}
		l.path, l.of, l.out = e.Path, "", false
		if e.DurationMs > 0 {
			l.ms = e.DurationMs
		}
		// The tracks played again while this one was being saved have its
		// file now.
		for _, w := range p.tracks {
			if w.of == e.ID {
				w.path, w.of = e.Path, ""
			}
		}
		p.write()
	case proto.TrackSkippedEvent:
		l := p.byID[e.ID]
		if l == nil {
			return
		}
		if e.Reason != proto.SkipDuplicate {
			l.out = true
			return
		}
		l.path, l.of = e.Path, e.Of
		if o := p.byID[e.Of]; o != nil && o.path != "" {
			l.path, l.of = o.path, ""
		}
		if l.path != "" {
			p.write()
		}
	}
}

// name is the playlist's file as the session ends: the one written, or the
// one its tracks still being saved go to; "" when none of its tracks goes
// in, or when it is off. It is written once more: turned on after the last
// track was saved, it has not been yet.
func (p *playlist) name() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !p.on() {
		return ""
	}
	pending := false
	for _, l := range p.tracks {
		if l.path != "" {
			p.write()
			return p.path
		}
		pending = pending || !l.out
	}
	if pending {
		return p.file()
	}
	return ""
}

// file is where the playlist is written: the output folder's Playlists,
// named after the session's start, with " (2)" and up when another session
// of that minute wrote one or took its name. The folder and name are
// picked once.
func (p *playlist) file() string {
	if p.path != "" {
		return p.path
	}
	p.root = p.out()
	base := p.start.Format("2006-01-02 15.04")
	p.path = filepath.Join(p.root, playlistDir, base+".m3u8")
	for n := 2; !p.names.claim(p.path); n++ {
		p.path = filepath.Join(p.root, playlistDir, fmt.Sprintf("%s (%d).m3u8", base, n))
	}
	return p.path
}

// playlistNames are the playlist files taken, written or not yet: a
// session's playlist is named as it ends, but written once its takes are
// saved, which can be after the next session of that minute picked one.
type playlistNames struct {
	mu    sync.Mutex
	taken map[string]bool
}

// claim takes path when no file is there and no playlist took it.
func (n *playlistNames) claim(path string) bool {
	if n == nil {
		return !exists(path)
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.taken[path] || exists(path) {
		return false
	}
	if n.taken == nil {
		n.taken = map[string]bool{}
	}
	n.taken[path] = true
	return true
}

// write hands the writer the tracks whose files are known, in the order
// they played, for a new file then put in place of the one before; nothing
// while off.
func (p *playlist) write() {
	if !p.on() {
		return
	}
	path := p.file()
	var b strings.Builder
	b.WriteString("#EXTM3U\n#PLAYLIST:" + strings.TrimSuffix(filepath.Base(path), ".m3u8") + "\n")
	for _, l := range p.tracks {
		if l.path == "" {
			continue
		}
		fmt.Fprintf(&b, "#EXTINF:%d,%s\n%s\n", (l.ms+500)/1000, oneLine(l.name), p.rel(l.path))
	}
	p.pending = &pendingWrite{path: path, data: b.String()}
	if !p.writing {
		p.writing = true
		go p.drain()
	}
}

// pendingWrite is a playlist's text and the file it goes to.
type pendingWrite struct{ path, data string }

// drain writes the pending text until none is left.
func (p *playlist) drain() {
	p.mu.Lock()
	for p.pending != nil {
		w := p.pending
		p.pending = nil
		p.mu.Unlock()
		if err := writeAtomic(w.path, w.data, p.rename); err != nil {
			p.log.Errorf("playlist %s: %v", filepath.Base(w.path), err)
		}
		p.mu.Lock()
	}
	p.writing = false
	p.idle.Broadcast()
	p.mu.Unlock()
}

// flush waits until the pending text is written, or given up.
func (p *playlist) flush() {
	p.mu.Lock()
	for p.writing {
		p.idle.Wait()
	}
	p.mu.Unlock()
}

// rel is a track's file from the playlist's folder, so the output folder
// can move whole; a file out of the output folder keeps its full path.
func (p *playlist) rel(path string) string {
	in, err := filepath.Rel(p.root, path)
	if err != nil || in == ".." || strings.HasPrefix(in, ".."+string(filepath.Separator)) {
		return path
	}
	r, err := filepath.Rel(filepath.Dir(p.path), path)
	if err != nil {
		return path
	}
	return r
}

// oneLine keeps a title on its #EXTINF line.
func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeAtomic writes data to a file beside path, then renames it to path
// with rename, so a reader never finds half a file.
func writeAtomic(path, data string, rename func(from, to string) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	// No dot in front: a Samba share reports a dot name Hidden, and a
	// Windows client can write that Hidden onto the file, which keeps it
	// through the rename (#961).
	f, err := os.CreateTemp(dir, filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	// A temp file is the user's alone; the playlist is read as the
	// recordings are.
	_ = f.Chmod(0o644)
	if _, err := f.WriteString(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}
