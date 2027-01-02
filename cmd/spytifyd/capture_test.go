package main

import (
	"path/filepath"
	"testing"

	"github.com/spytify/spytify/internal/settings"
)

// The media session capture is written next to the log while
// debug.media_session_capture is on, and not at all while it is off: the
// watch asks at each read, so turning it on or off takes effect at once.
func TestTheMediaSessionCaptureFollowsItsSetting(t *testing.T) {
	dir := t.TempDir()
	store, err := settings.Open(filepath.Join(dir, "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	path := sessionCapture(store, dir)
	if got := path(); got != "" {
		t.Fatalf("off by default, the capture goes to %q", got)
	}
	if _, rejected, _, err := store.Set(map[string]any{"debug.media_session_capture": true}); err != nil || len(rejected) > 0 {
		t.Fatalf("turning it on: %v %v", err, rejected)
	}
	if got, want := path(), filepath.Join(dir, "media-session.jsonl"); got != want {
		t.Fatalf("on, the capture goes to %q, want %q", got, want)
	}
	if _, rejected, _, err := store.Set(map[string]any{"debug.media_session_capture": false}); err != nil || len(rejected) > 0 {
		t.Fatalf("turning it off: %v %v", err, rejected)
	}
	if got := path(); got != "" {
		t.Fatalf("turned off, the capture still goes to %q", got)
	}
}
