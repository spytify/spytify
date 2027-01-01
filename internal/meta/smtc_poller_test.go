package meta

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A cover that cannot be saved, the temporary folder gone, is said once
// and costs the track nothing.
func TestACoverThatCannotBeSaved(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "gone")
	for _, k := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(k, missing)
	}
	th := &thumbnail{data: []byte("cover")}
	api := &fakeSMTC{reads: []fakeRead{{s: &smtcSession{Status: "playing", Title: "Song", Artist: "Artist", Length: time.Minute, Thumbnail: th.read}}}}
	var p smtcPoller
	now := time.Now()
	got := p.poll(api, []string{"player"}, now)
	if !strings.HasPrefix(got.Error, "cover: ") || got.Track == nil || got.Track.Name != "Song" || got.Track.ArtworkURL != "" || p.coverFile != "" {
		t.Fatalf("poll %+v, track %+v, file %q", got, got.Track, p.coverFile)
	}
	if got = p.poll(api, []string{"player"}, now); got.Error != "" || th.reads != 1 {
		t.Fatalf("the cover was read %d times; poll %+v", th.reads, got)
	}
}

// A path as a file URL: a drive's gets a slash before it, and what a URL
// cannot hold is escaped.
func TestAFileURL(t *testing.T) {
	for in, want := range map[string]string{
		"/tmp/spytify-cover-1":                       "file:///tmp/spytify-cover-1",
		"C:/Users/u/AppData/Local/Temp/spytify-1":    "file:///C:/Users/u/AppData/Local/Temp/spytify-1",
		"C:/Users/A B/AppData/Local/Temp/spytify-1#": "file:///C:/Users/A%20B/AppData/Local/Temp/spytify-1%23",
	} {
		if got := fileURL(in); got != want {
			t.Errorf("fileURL(%q) = %q, want %q", in, got, want)
		}
	}
}
