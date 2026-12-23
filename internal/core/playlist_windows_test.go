package core

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

// A playlist another program reads for a moment, as a virus scanner, a cloud
// drive or a player does, is put in place once it lets go: Windows refuses
// the rename until then, and the rename is tried again.
func TestAPlaylistHeldForAMomentIsStillWritten(t *testing.T) {
	l := newListening(t)
	l.started("s-001", "M83", "Intro", 134000)
	l.saved("s-001", "M83 - Intro.flac", 134000)
	path := filepath.Join(l.root, "Playlists", "2026-11-03 14.20.m3u8")
	if got := l.file("2026-11-03 14.20.m3u8"); !strings.Contains(got, "Intro") {
		t.Fatalf("first playlist %q", got)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ, windows.FILE_SHARE_READ, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	time.AfterFunc(600*time.Millisecond, func() { windows.CloseHandle(h) })
	l.started("s-002", "M83", "Wait", 174000)
	l.saved("s-002", "M83 - Wait.flac", 174000)
	if got := l.file("2026-11-03 14.20.m3u8"); !strings.Contains(got, "Wait") {
		t.Errorf("playlist %q, want Wait in it once the file is let go", got)
	}
}
