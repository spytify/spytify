package fake

import (
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"
)

func load(t *testing.T, name string) *Timeline {
	t.Helper()
	tl, err := Load(filepath.Join("..", "..", "testdata", "timelines", name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return tl
}

// Tracks get a cover from testdata/covers, shuffled by the seed: the same
// on every run, and a different one for each of ten tracks. Ads get none.
func TestTracksGetACoverAndAdsDoNot(t *testing.T) {
	tl := load(t, "jitter")
	picked := map[string]bool{}
	for i, it := range tl.Items {
		if !strings.Contains(filepath.ToSlash(it.Art), "testdata/covers/cover-") {
			t.Fatalf("item %d has cover %q", i, it.Art)
		}
		picked[it.Art] = true
	}
	if len(picked) != 10 {
		t.Errorf("ten tracks share %d covers", len(picked))
	}
	again := load(t, "jitter")
	for i := range tl.Items {
		if again.Items[i].Art != tl.Items[i].Art {
			t.Fatalf("item %d got another cover on a second load", i)
		}
	}
	for i, it := range load(t, "ads").Items {
		if (it.Kind == "ad") != (it.Art == "") {
			t.Errorf("ads.json item %d (%s) has cover %q", i, it.Kind, it.Art)
		}
	}
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	if url := p.Info(0).ArtURL; !strings.HasPrefix(url, "file:///") {
		t.Errorf("the player reports art %q", url)
	}
}

// An item's art, relative to its timeline, becomes a file URL that reaches
// it, though the timeline was loaded by a relative path.
func TestRelativeArtBecomesAReachableURL(t *testing.T) {
	tl, err := Load(filepath.Join("..", "..", "testdata", "timelines", "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewPlayer(tl, false)
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(p.Info(0).ArtURL)
	if err != nil {
		t.Fatal(err)
	}
	path := u.Path
	if runtime.GOOS == "windows" {
		path = strings.TrimPrefix(path, "/")
	}
	if _, err := os.Stat(filepath.FromSlash(path)); err != nil {
		t.Fatalf("art %s: %v", p.Info(0).ArtURL, err)
	}
}

// A timeline can carry a block that another fake player reads: "smtc" for
// the Windows fake player. Load ignores it, and the timeline plays as it
// would without it. The "media_session" block both players read: this one
// tells its media session as the block says, and the rest of the timeline
// is the same.
func TestBlocksForOtherPlayersAreIgnored(t *testing.T) {
	const plain = `{"name": "blocks", "seed": 3, "tail_ms": 500, "items": [
		{"artist": "A", "title": "One", "album": "B", "length_ms": 3000, "gap_ms": 500},
		{"artist": "A", "title": "Two", "album": "B", "length_ms": 2000}]`
	const smtc = `, "smtc": {"app": "fakeplayer", "playback_type": "music"}`
	const session = `, "media_session": {"report_every_ms": 4500, "title_lag_ms": 800, "timeline_lag_ms": 3500,
			"status_lag_ms": 3000, "no_timeline": [{"at_ms": 1000, "for_ms": 500}],
			"no_playback_info": [{"at_ms": 2000, "for_ms": 250}]}`
	dir := t.TempDir()
	loadText := func(name, text string) *Timeline {
		t.Helper()
		path := filepath.Join(dir, name+".json")
		if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		tl, err := Load(path)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		return tl
	}
	want := loadText("plain", plain+"}")
	got := loadText("with-smtc", plain+smtc+"}")
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("with the smtc block the timeline reads\n%+v\nwithout it\n%+v", got, want)
	}
	both := loadText("with-session", plain+smtc+session+"}")
	if s := both.session; s == nil || s.ReportEveryMs != 4500 || s.TimelineLagMs != 3500 || len(s.NoTimeline) != 1 || len(s.NoPlaybackInfo) != 1 {
		t.Fatalf("the media_session block reads %+v", s)
	}
	if _, err := NewPlayer(both, false); err != nil {
		t.Fatal(err)
	}
	both.session = nil
	if !reflect.DeepEqual(both, want) {
		t.Fatalf("besides its media session the timeline reads\n%+v\nwithout it\n%+v", both, want)
	}
}
