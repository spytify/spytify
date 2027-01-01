package ui

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/test"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
)

// The tests of this file pin the Library's rows as newLibraryScreen makes
// and fills them today, its buttons, and how it asks for a redraw.

// libraryRowView is what a row of the Library shows.
type libraryRowView struct {
	file, heading bool     // which part shows
	lines         []string // the file's title and artists
	badges        []string // the badges shown
	headingText   []string // the album's name and note
}

// viewRow reads what the row o shows.
func viewRow(o fyne.CanvasObject) libraryRowView {
	stack := o.(*fyne.Container)
	box, heading := stack.Objects[0].(*fyne.Container), stack.Objects[1].(*fyne.Container)
	v := libraryRowView{file: box.Visible(), heading: heading.Visible()}
	for _, s := range box.Objects[0].(*fyne.Container).Objects[1].(*widget.RichText).Segments {
		v.lines = append(v.lines, s.(*widget.TextSegment).Text)
	}
	for _, b := range box.Objects[2].(*fyne.Container).Objects[0].(*fyne.Container).Objects {
		if b.Visible() {
			v.badges = append(v.badges, b.(*fyne.Container).Objects[0].(*badge).text)
		}
	}
	for _, s := range heading.Objects[1].(*widget.RichText).Segments {
		v.headingText = append(v.headingText, s.(*widget.TextSegment).Text)
	}
	return v
}

// drawRow makes a new row and fills it with row id.
func drawRow(l *libraryScreen, id int) fyne.CanvasObject {
	o := l.list.create()
	l.list.update(id, o)
	return o
}

// A file's row shows its title, out of its marks, over its artists, and a
// badge per mark, four at most; an album's row its heading alone. A row
// drawn for an id past the rows stays as it was.
func TestALibraryRowShowsItsFileOrItsAlbum(t *testing.T) {
	order := []string{
		"Air - Playground Love.flac",
		"Air - Wait (partial) (muted).mp3",
		"Air - Wait(partial).mp3",
		"M83 - Lune (partial) (pause fade) (low volume) (muted).flac",
		"Intermission.wav",
		filepath.Join("M83", "Hurry Up", "M83 - Midnight City.flac"),
	}
	files := map[string]string{}
	for _, name := range order {
		files[name] = ""
	}
	_, lib, _, _ := libraryOf(t, files, order...)
	for i, want := range []libraryRowView{
		{file: true, lines: []string{"Playground Love", "Air"}},
		{file: true, lines: []string{"Wait", "Air"}, badges: []string{lang.Partial, lang.Muted}},
		{file: true, lines: []string{"Wait(partial)", "Air"}, badges: []string{lang.Partial}},
		{file: true, lines: []string{"Lune", "M83"}, badges: []string{lang.Partial, lang.PauseFade, lang.LowVolume, lang.Muted}},
		{file: true, lines: []string{"Intermission"}},
		{file: true, lines: []string{"Midnight City", "M83"}},
	} {
		got := viewRow(drawRow(lib, i))
		got.headingText = nil
		if !slices.Equal(got.lines, want.lines) || !slices.Equal(got.badges, want.badges) || got.file != want.file || got.heading != want.heading {
			t.Errorf("row %d (%s): %+v, want %+v", i, lib.rows[i].file.rel, got, want)
		}
	}

	lib.sortBy.SetSelected(byAlbum)
	if got := viewRow(drawRow(lib, 0)); got.file || !got.heading || !slices.Equal(got.headingText, []string{"Hurry Up", "   M83 · 1 file"}) {
		t.Errorf("an album's row: %+v", got)
	}
	if got := viewRow(drawRow(lib, 1)); !got.file || got.heading || !slices.Equal(got.lines, []string{"Midnight City", "M83"}) {
		t.Errorf("the album's file: %+v", got)
	}

	o := drawRow(lib, 1)
	before := viewRow(o)
	for _, id := range []int{len(lib.rows), len(lib.rows) + 5} {
		lib.list.update(id, o)
		if got := viewRow(o); !slices.Equal(got.lines, before.lines) || got.file != before.file || got.heading != before.heading {
			t.Errorf("row %d of %d: %+v, it was %+v", id, len(lib.rows), got, before)
		}
	}
}

// A Library of one take with the four marks a name can carry: the count
// says one file, and at the narrowest the window goes, the row keeps its
// four badges and its buttons in the row, after its title.
func TestALibraryOfOneTakeWithFourMarks(t *testing.T) {
	name := "M83 - Lune (partial) (pause fade) (low volume) (muted).flac"
	a, lib, dir, _ := libraryOf(t, map[string]string{name: ""}, name)
	if got, want := lib.count.Segments[0].(*widget.TextSegment).Text, "1 file in "+settings.ShortHome(dir); got != want {
		t.Errorf("the count says %q, want %q", got, want)
	}
	// The pictures show a listener's folder, not this test's.
	setCaption(lib.count, pluralFiles(1, 1, "/Users/listener/Music/Spytify"))
	snapshot(t, a, "library-four-marks")

	a.win.Resize(a.win.Content().MinSize())
	a.render()
	all := drawnRows(t, lib.list)
	row, ok := all["Lune"]
	if !ok {
		t.Fatalf("no row for Lune at the narrowest: %d rows", len(all))
	}
	var badges []string
	for _, o := range row.row.Objects[2].(*fyne.Container).Objects[0].(*fyne.Container).Objects {
		if o.Visible() {
			badges = append(badges, o.(*fyne.Container).Objects[0].(*badge).text)
		}
	}
	if want := []string{lang.Partial, lang.PauseFade, lang.LowVolume, lang.Muted}; !slices.Equal(badges, want) {
		t.Errorf("at the narrowest, the badges %q, want %q", badges, want)
	}
	if got := words(row.lines); len(got) != 2 || got[0] == "" || got[1] == "" {
		t.Errorf("at the narrowest, the row says %q", got)
	}
	insideRows(t, all)
	snapshot(t, a, "library-four-marks-narrow")
}

// A file's buttons show it in its folder, play it and move it to the trash,
// as the file the row shows last.
func TestALibraryRowsButtonsActOnItsFile(t *testing.T) {
	order := []string{"Air - Playground Love.flac", "M83 - Wait.mp3"}
	_, lib, dir, _ := libraryOf(t, map[string]string{order[0]: "", order[1]: ""}, order...)
	var revealed, played, trashed []string
	defer func(r, o func(string) error) { reveal, openPath = r, o }(reveal, openPath)
	reveal = func(p string) error { revealed = append(revealed, p); return nil }
	openPath = func(p string) error { played = append(played, p); return nil }
	real := moveToTrash
	t.Cleanup(func() { moveToTrash = real })
	bin := t.TempDir()
	moveToTrash = func(p string) error {
		trashed = append(trashed, p)
		return os.Rename(p, filepath.Join(bin, filepath.Base(p)))
	}
	o := drawRow(lib, 0)
	lib.list.update(1, o)
	after := o.(*fyne.Container).Objects[0].(*fyne.Container).Objects[2].(*fyne.Container)
	tap := func(i int) { after.Objects[i].(*fyne.Container).Objects[0].(*rowButton).OnTapped() }
	tap(1)
	tap(2)
	wait := filepath.Join(dir, order[1])
	if !slices.Equal(revealed, []string{wait}) || !slices.Equal(played, []string{wait}) {
		t.Errorf("revealed %q, played %q, want %s", revealed, played, wait)
	}
	tap(3)
	if !slices.Equal(trashed, []string{wait}) || !slices.Equal(rowNames(lib), order[:1]) {
		t.Errorf("trashed %q, rows %q", trashed, rowNames(lib))
	}
}

// libraryButton is the Library's footer button labelled text.
func libraryButton(t *testing.T, l *libraryScreen, text string) *button {
	t.Helper()
	for _, b := range visible[*button](l.root) {
		if b.Text == text {
			return b
		}
	}
	t.Fatalf("no %s button", text)
	return nil
}

// Rescan reads the folder again; Open folder opens it, and does nothing
// while there is none.
func TestTheLibraryFooterRescansAndOpensTheFolder(t *testing.T) {
	_, lib, dir, _ := libraryOf(t, map[string]string{"A - B.flac": ""}, "A - B.flac")
	var opened []string
	defer func(o func(string) error) { openPath = o }(openPath)
	openPath = func(p string) error { opened = append(opened, p); return nil }
	if err := os.WriteFile(filepath.Join(dir, "C - D.flac"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if len(lib.all) != 1 {
		t.Fatalf("%d files before the rescan", len(lib.all))
	}
	test.Tap(libraryButton(t, lib, lang.Rescan))
	if len(lib.all) != 2 {
		t.Errorf("%d files after the rescan", len(lib.all))
	}
	test.Tap(libraryButton(t, lib, lang.OpenFolder))
	if !slices.Equal(opened, []string{dir}) {
		t.Errorf("opened %q, want %s", opened, dir)
	}

	values := defaults()
	values["output.dir"] = ""
	a, _ := connectedTestApp(t, values)
	a.showTab(tabLibrary)
	a.render()
	none := a.screens[tabLibrary].(*libraryScreen)
	if none.folder != "" {
		t.Fatalf("the folder is %q", none.folder)
	}
	opened = nil
	test.Tap(libraryButton(t, none, lang.OpenFolder))
	if len(opened) != 0 {
		t.Errorf("opened %q with no folder", opened)
	}
}

// A cover or tags that came in ask the toolkit's goroutine for one redraw,
// which those that come in meanwhile join; tests, which draw by hand, are
// asked for none.
func TestCoversAndTagsAskForOneRedraw(t *testing.T) {
	// WAV files: the Library loads no cover for them, which would ask too.
	order := []string{"Air - Playground Love.wav", "M83 - Wait.wav"}
	a, lib, _, _ := libraryOf(t, map[string]string{order[0]: "", order[1]: ""}, order...)
	lib.sortBy.SetSelected(byAlbum)
	calls := make(chan func(), 2)
	fyne.SetCurrentApp(queuedApp{a.fa, queuedDriver{a.fa.Driver(), calls}})
	defer fyne.SetCurrentApp(a.fa)
	asked := func() int { return len(calls) }
	lib.tagged.loaded()
	lib.covers.loaded()
	if n := asked(); n != 0 || lib.redraw.Load() {
		t.Fatalf("drawn by hand: %d redraws asked, one waiting %v", n, lib.redraw.Load())
	}
	a.opts.ManualRender = false
	defer func() { a.opts.ManualRender = true }()
	lib.tagged.loaded()
	lib.covers.loaded()
	lib.tagged.loaded()
	if n := asked(); n != 1 || !lib.redraw.Load() {
		t.Fatalf("%d redraws asked, one waiting %v", n, lib.redraw.Load())
	}
	// The redraw is loaded: tags that name an album group the files again.
	var air libraryFile
	for _, f := range lib.all {
		if f.rel == order[0] {
			air = f
		}
	}
	lib.tagged.mu.Lock()
	lib.tagged.read[air.key()] = trackTags{title: "Playground Love", artist: "Air", album: "Moon Safari", albumArtist: "Air"}
	lib.tagged.mu.Unlock()
	(<-calls)()
	if lib.redraw.Load() {
		t.Error("a redraw still waits once drawn")
	}
	if got := rowNames(lib); !slices.Contains(got, "# Moon Safari | Air · 1 file") {
		t.Errorf("the redraw did not group the files again: %q", got)
	}
	lib.covers.loaded()
	select {
	case <-calls:
	case <-time.After(time.Second):
		t.Error("no redraw asked once the last one was drawn")
	}
}
