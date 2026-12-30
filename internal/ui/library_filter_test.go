package ui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
)

// The tests of this file pin the Library's filter as it works today, input
// by input: the kinds of take a file's name makes it, the filter's label,
// the search, the order and the empty list's hint.

// filterOf is a Library screen with only the filter's boxes, those of
// ticked ticked.
func filterOf(t *testing.T, ticked ...string) *libraryScreen {
	t.Helper()
	test.NewTempApp(t)
	l := &libraryScreen{takes: map[string]*widget.Check{}}
	for _, k := range takeKinds {
		l.takes[k] = widget.NewCheck(k, nil)
		l.takes[k].Checked = slices.Contains(ticked, k)
	}
	return l
}

// A badge per mark in the file's name, not its folders', in the order the
// name has them: the case, and a space or an underscore between two words,
// do not count. Only marks side by side that are the same make one badge.
func TestTakeBadgesFollowTheMarksOfTheName(t *testing.T) {
	for _, c := range []struct {
		name string
		want []string
	}{
		{"Air - Playground Love.flac", nil},
		{"Air - Playground Love (partial).flac", []string{lang.Partial}},
		{"Air - Playground Love (PARTIAL).flac", []string{lang.Partial}},
		{"Air - Playground Love(partial).flac", []string{lang.Partial}},
		{"Air - Playground Love (partial)x.flac", []string{lang.Partial}},
		{"Air_-_Playground_Love_(low_quality).mp3", []string{lang.LowQuality}},
		{"Air - Playground Love (low_quality).mp3", []string{lang.LowQuality}},
		{"Air - Playground Love (Pause_Fade) (low volume) (muted).mp3", []string{lang.PauseFade, lang.LowVolume, lang.Muted}},
		{"Air - Playground Love (partial) (low quality) (pause fade) (low volume) (muted).m4a",
			[]string{lang.Partial, lang.LowQuality, lang.PauseFade, lang.LowVolume, lang.Muted}},
		// The name's order, not the recorder's.
		{"Air - Playground Love (muted) (partial).flac", []string{lang.Muted, lang.Partial}},
		{"Air - Playground Love (muted) (muted).flac", []string{lang.Muted}},
		{"Air - Playground Love (muted) (partial) (muted).flac", []string{lang.Muted, lang.Partial, lang.Muted}},
		{"Air - Playground Love ( partial ).flac", nil},
		{"Air - Playground Love (lowquality).flac", nil},
		{"Air - Playground Love partial.flac", nil},
		{filepath.Join("Air (partial)", "Air - Playground Love.flac"), nil},
		{filepath.Join("Air", "Air - Playground Love (muted).flac"), []string{lang.Muted}},
	} {
		if got := takeBadges(c.name); !slices.Equal(got, c.want) {
			t.Errorf("takeBadges(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// A file is of each kind its badges make it, once, in the order they come
// first: Partial and Low quality are their own, every other mark is a
// Volume issue, and a file with none is Complete.
func TestKindsOfAFileFollowItsBadges(t *testing.T) {
	for _, c := range []struct {
		name string
		want []string
	}{
		{"Air - Playground Love.flac", []string{takeComplete}},
		{"Air - Playground Love (low volume).flac", []string{takeVolume}},
		{"Air - Playground Love (pause fade) (muted).flac", []string{takeVolume}},
		{"Air - Playground Love (muted) (partial).flac", []string{takeVolume, takePartial}},
		{"Air - Playground Love (low quality) (partial).flac", []string{takeLowQuality, takePartial}},
		{"Air - Playground Love (partial) (low quality) (pause fade) (muted).flac", []string{takePartial, takeLowQuality, takeVolume}},
		{"Air - Playground Love (partial) (partial).flac", []string{takePartial}},
	} {
		if got := kindsOf(c.name); !slices.Equal(got, c.want) {
			t.Errorf("kindsOf(%q) = %q, want %q", c.name, got, c.want)
		}
	}
}

// The row's title loses each mark with the space or underscore before it,
// whatever its case; a mark with nothing before it stays.
func TestTakeMarkerTakesTheMarksOutOfATitle(t *testing.T) {
	for title, want := range map[string]string{
		"Wait":                         "Wait",
		"Wait (partial)":               "Wait",
		"Wait_(low_quality)":           "Wait",
		"Wait (Partial) (Muted)":       "Wait",
		"Wait (pause fade) 2":          "Wait 2",
		"Wait  (low volume)":           "Wait ",
		"Wait(partial)":                "Wait(partial)",
		"(muted)":                      "(muted)",
		"Wait (partial) (live)":        "Wait (live)",
		"Wait (low quality) (partial)": "Wait",
	} {
		if got := takeMarker.ReplaceAllString(title, ""); got != want {
			t.Errorf("%q without its marks is %q, want %q", title, got, want)
		}
	}
}

// The filter's label names the boxes ticked, in their order, but for none
// or all of them.
func TestTheFilterLabelNamesTheBoxesTicked(t *testing.T) {
	for mask := range 1 << len(takeKinds) {
		var ticked []string
		for i, k := range takeKinds {
			if mask&(1<<i) != 0 {
				ticked = append(ticked, k)
			}
		}
		want := strings.Join(ticked, ", ")
		switch len(ticked) {
		case 0:
			want = lang.NoFiles
		case len(takeKinds):
			want = lang.AllFiles
		}
		if got := filterOf(t, ticked...).takesLabel(); got != want {
			t.Errorf("%q ticked: the label says %q, want %q", ticked, got, want)
		}
	}
}

// The filter keeps a file when one of its kinds is ticked.
func TestTheFilterKeepsAFileWhenOneOfItsKindsIsTicked(t *testing.T) {
	both := "Air - Playground Love (partial) (muted).flac"
	for _, c := range []struct {
		ticked []string
		name   string
		want   bool
	}{
		{takeKinds, "Air - Playground Love.flac", true},
		{nil, "Air - Playground Love.flac", false},
		{nil, both, false},
		{[]string{takeComplete}, "Air - Playground Love.flac", true},
		{[]string{takeComplete}, both, false},
		{[]string{takePartial}, both, true},
		{[]string{takeVolume}, both, true},
		{[]string{takeLowQuality}, both, false},
		{[]string{takeLowQuality}, "Air - Playground Love.flac", false},
		{[]string{takeLowQuality}, "Air - Playground Love (low quality).flac", true},
	} {
		if got := filterOf(t, c.ticked...).kept(libraryFile{rel: c.name}); got != c.want {
			t.Errorf("%q ticked, %q kept %v, want %v", c.ticked, c.name, got, c.want)
		}
	}
}

// The count says how many files show, of how many, in which folder: none
// without a folder.
func TestTheLibraryCountSaysHowManyFilesShow(t *testing.T) {
	for _, c := range []struct {
		shown, all int
		folder     string
		want       string
	}{
		{3, 3, "", ""},
		{0, 0, "", ""},
		{0, 0, "~/Spytify", "0 files in ~/Spytify"},
		// today: "1 files", where the album headings say "1 file" (issue draft L2).
		{1, 1, "~/Spytify", "1 files in ~/Spytify"},
		{3, 3, "~/Spytify", "3 files in ~/Spytify"},
		{0, 3, "~/Spytify", "0 of 3 files in ~/Spytify"},
		{1, 3, "~/Spytify", "1 of 3 files in ~/Spytify"},
		{2, 3, `D:\Music`, `2 of 3 files in D:\Music`},
	} {
		if got := pluralFiles(c.shown, c.all, c.folder); got != c.want {
			t.Errorf("pluralFiles(%d, %d, %q) = %q, want %q", c.shown, c.all, c.folder, got, c.want)
		}
	}
	for n, want := range map[int]string{0: "0 files", 1: "1 file", 2: "2 files", 1000: "1000 files"} {
		if got := countFiles(n); got != want {
			t.Errorf("countFiles(%d) = %q, want %q", n, got, want)
		}
	}
}

// The search keeps the files whose path in the output folder holds it, case
// aside and its ends trimmed: the folders and the extension count, as the
// marks do; the tags do not.
func TestTheLibrarySearchLooksInThePathInTheFolder(t *testing.T) {
	order := []string{
		filepath.Join("M83", "Hurry Up", "M83 - Midnight City.flac"),
		"M83 - Wait (partial).mp3",
		filepath.Join("Air", "Moon Safari", "Air - La Femme.mp3"),
		"Air - Playground Love.FLAC",
	}
	files := map[string]string{}
	for _, name := range order {
		files[name] = ""
	}
	_, lib, _, _ := libraryOf(t, files, order...)
	for _, c := range []struct {
		search string
		want   []string
	}{
		{"", []string{"M83 - Midnight City.flac", "M83 - Wait (partial).mp3", "Air - La Femme.mp3", "Air - Playground Love.FLAC"}},
		{"wait", []string{"M83 - Wait (partial).mp3"}},
		{"  WAIT  ", []string{"M83 - Wait (partial).mp3"}},
		{"hurry up", []string{"M83 - Midnight City.flac"}},
		{"moon safari", []string{"Air - La Femme.mp3"}},
		{"air", []string{"Air - La Femme.mp3", "Air - Playground Love.FLAC"}},
		{".mp3", []string{"M83 - Wait (partial).mp3", "Air - La Femme.mp3"}},
		{".flac", []string{"M83 - Midnight City.flac", "Air - Playground Love.FLAC"}},
		{"(partial)", []string{"M83 - Wait (partial).mp3"}},
		{"m83 - midnight", []string{"M83 - Midnight City.flac"}},
		{"midnight  city", nil},
		{"zzz", nil},
	} {
		lib.search.SetText(c.search)
		if got := rowNames(lib); !slices.Equal(got, c.want) {
			t.Errorf("search %q: %q, want %q", c.search, got, c.want)
		}
	}
}

// Newest lists the files by their time, newest first; Name by their path
// in the folder, case aside; the Album view by album, the files shown in
// its order.
func TestTheLibrarySortsByTimeOrByPath(t *testing.T) {
	order := []string{
		"b - Second.mp3",
		filepath.Join("Air", "Moon Safari", "Air - La Femme.mp3"),
		"A - First.flac",
		"Air - Playground Love.flac",
		"c - Third.wav",
	}
	files := map[string]string{}
	for _, name := range order {
		files[name] = ""
	}
	_, lib, _, _ := libraryOf(t, files, order...)
	for _, c := range []struct {
		sortBy string
		want   []string
	}{
		{lang.Newest, []string{"b - Second.mp3", "Air - La Femme.mp3", "A - First.flac", "Air - Playground Love.flac", "c - Third.wav"}},
		{lang.Name, []string{"A - First.flac", "Air - Playground Love.flac", "Air - La Femme.mp3", "b - Second.mp3", "c - Third.wav"}},
		{byAlbum, []string{"# Moon Safari | Air · 1 file", "Air - La Femme.mp3",
			"# " + noAlbum + " | 4 files", "A - First.flac", "Air - Playground Love.flac", "b - Second.mp3", "c - Third.wav"}},
	} {
		lib.sortBy.SetSelected(c.sortBy)
		if got := rowNames(lib); !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.sortBy, got, c.want)
		}
		var shown []string
		for _, f := range lib.shown {
			shown = append(shown, filepath.Base(f.rel))
		}
		var files []string
		for _, name := range c.want {
			if !strings.HasPrefix(name, "# ") {
				files = append(files, name)
			}
		}
		if !slices.Equal(shown, files) {
			t.Errorf("%s: the files shown are %q, want %q", c.sortBy, shown, files)
		}
	}
}

// The empty list says why it is empty: an empty folder first, then a
// search that matches nothing, then no box ticked, then the kinds left out.
func TestTheEmptyLibrarySaysWhy(t *testing.T) {
	for _, c := range []struct {
		name   string
		files  []string
		ticked []string
		search string
		hint   string // "%s" is the folder; "" when the list shows
		count  string // "%s" is the folder
	}{
		{"an empty folder", nil, takeKinds, "", lang.LibraryEmpty, "0 files in %s"},
		{"an empty folder searched", nil, takeKinds, "air", lang.LibraryEmpty, "0 files in %s"},
		{"an empty folder with no box ticked", nil, nil, "", lang.LibraryEmpty, "0 files in %s"},
		{"no box ticked", []string{"A - B.flac"}, nil, "", lang.TickAKind, "0 of 1 files in %s"},
		{"no box ticked, searched", []string{"A - B.flac"}, nil, "b", fmt.Sprintf(lang.NothingMatches, "b"), "0 of 1 files in %s"},
		{"Complete unticked, no file of the kinds ticked", []string{"A - B.flac"}, []string{takePartial}, "", lang.NoTakesYet, "0 of 1 files in %s"},
		{"Complete unticked, takes of other kinds", []string{"A - B (partial).flac"}, []string{takeVolume}, "", lang.NoTakesYet, "0 of 1 files in %s"},
		{"Complete ticked, only takes", []string{"A - B (partial).flac"}, []string{takeComplete}, "", lang.OnlyTakes, "0 of 1 files in %s"},
		{"Complete and Partial ticked, only volume issues", []string{"A - B (muted).flac"}, []string{takeComplete, takePartial}, "", lang.OnlyTakes, "0 of 1 files in %s"},
		{"a search that matches nothing", []string{"A - B.flac"}, takeKinds, "  Zz ", fmt.Sprintf(lang.NothingMatches, "  Zz "), "0 of 1 files in %s"},
		{"a search that matches a file left out", []string{"A - B (partial).flac"}, []string{takeComplete}, "b", fmt.Sprintf(lang.NothingMatches, "b"), "0 of 1 files in %s"},
		{"a file shown", []string{"A - B.flac"}, takeKinds, "", "", "1 files in %s"},
		{"a file shown, searched", []string{"A - B.flac", "C - D.flac"}, takeKinds, " a - b ", "", "1 of 2 files in %s"},
	} {
		t.Run(c.name, func(t *testing.T) {
			files := map[string]string{}
			for _, name := range c.files {
				files[name] = ""
			}
			_, lib, dir, _ := libraryOf(t, files, c.files...)
			tick(lib, c.ticked...)
			lib.search.SetText(c.search)
			folder := settings.ShortHome(dir)
			hint := c.hint
			if strings.Contains(hint, "%s") {
				hint = fmt.Sprintf(hint, folder)
			}
			if c.hint == "" {
				if lib.empty.Visible() || !lib.list.Visible() {
					t.Errorf("the list is hidden: %q", lib.hint.Text)
				}
			} else if !lib.empty.Visible() || lib.list.Visible() || lib.hint.Text != hint {
				t.Errorf("empty state shown %v, list shown %v, hint %q, want %q", lib.empty.Visible(), lib.list.Visible(), lib.hint.Text, hint)
			}
			if got, want := lib.count.Segments[0].(*widget.TextSegment).Text, fmt.Sprintf(c.count, folder); got != want {
				t.Errorf("the count says %q, want %q", got, want)
			}
		})
	}
}

// Once covers or tags came in, the rows are drawn again. Only in the Album
// view, and only when the tags of a file whose album waited for them came
// in, are the files filtered and grouped again: a file the folder gained
// meanwhile shows only then.
func TestTheLibraryGroupsAgainOnlyForTagsItWaitedFor(t *testing.T) {
	order := []string{"Air - Playground Love.mp3", filepath.Join("M83", "Hurry Up", "M83 - Wait.mp3")}
	_, lib, dir, _ := libraryOf(t, map[string]string{order[0]: "", order[1]: ""}, order...)
	gained := libraryFile{path: filepath.Join(dir, "Late - Comer.mp3"), rel: "Late - Comer.mp3"}
	lib.all = append(lib.all, gained)
	before := rowNames(lib)
	lib.loaded()
	if got := rowNames(lib); !slices.Equal(got, before) {
		t.Errorf("Newest: the rows changed to %q", got)
	}

	lib.sortBy.SetSelected(byAlbum)
	want := []string{"# Hurry Up | M83 · 1 file", "M83 - Wait.mp3", "# " + noAlbum + " | 2 files", "Air - Playground Love.mp3", "Late - Comer.mp3"}
	if got := rowNames(lib); !slices.Equal(got, want) {
		t.Fatalf("the Album view: %q, want %q", got, want)
	}
	// Only the files at the top of the folder wait for their tags.
	var air libraryFile
	for _, f := range lib.all {
		if f.rel == order[0] {
			air = f
		}
	}
	if !slices.Equal(lib.unread, []string{air.key(), gained.key()}) {
		t.Fatalf("waiting for the tags of %q", lib.unread)
	}
	lib.all = append(lib.all, libraryFile{path: filepath.Join(dir, "Later - Still.mp3"), rel: "Later - Still.mp3"})
	lib.loaded()
	if got := rowNames(lib); !slices.Equal(got, want) {
		t.Errorf("no tags came in: the rows changed to %q", got)
	}
	lib.tagged.mu.Lock()
	lib.tagged.read[air.key()] = trackTags{title: "Playground Love", artist: "Air", album: "The Virgin Suicides", albumArtist: "Air"}
	lib.tagged.mu.Unlock()
	lib.loaded()
	want = []string{"# Hurry Up | M83 · 1 file", "M83 - Wait.mp3", "# The Virgin Suicides | Air · 1 file", "Air - Playground Love.mp3",
		"# " + noAlbum + " | 2 files", "Late - Comer.mp3", "Later - Still.mp3"}
	if got := rowNames(lib); !slices.Equal(got, want) {
		t.Errorf("the tags came in: %q, want %q", got, want)
	}
}
