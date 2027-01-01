package ui

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
)

type libraryFile struct {
	path    string
	rel     string
	size    int64
	modTime time.Time
}

// libraryScreen lists every audio file in the output folder, newest first,
// by name or by album, with a search box and a filter of the partial takes.
// The SQLite index of the plan replaces the folder scan when bulk re-tagging
// lands.
type libraryScreen struct {
	app    *App
	root   fyne.CanvasObject
	search *keyEntry
	sortBy *selectField
	list   *cardList
	count  *widget.RichText
	empty  fyne.CanvasObject
	hint   *widget.Label
	takes  map[string]*widget.Check // the filter's box for each kind of file
	kinds  *checkSelect             // the filter: those boxes, in a dropdown

	folder string
	all    []libraryFile
	shown  []libraryFile
	// rows is the list's: the files shown, under their albums' headings in
	// the Album view. unread is the keys of the files there whose album only
	// their tags can tell, not read yet.
	rows   []libraryRow
	unread []string

	covers *covers
	tagged *tagCache
	ffOnce sync.Once
	ff     *encode.FFmpeg
	// ffFound is set once ffmpeg was looked for, ff then holding it or nil.
	ffFound atomic.Bool
	// readCover reads the picture a file holds for the tests; nil, ffmpeg
	// does.
	readCover func(ctx context.Context, path string) ([]byte, error)
	// disk keeps the covers' thumbnails between launches.
	disk thumbCache
	// redraw is set while a redraw for covers or tags that came in waits
	// for the toolkit's goroutine: those that come in meanwhile join it.
	redraw atomic.Bool
}

// libraryRow is a row of the list: a file, or the heading of an album.
type libraryRow struct {
	file    libraryFile
	heading string // the album's name, on a heading's row
	note    string // the album's artist and how many files it has
}

func newLibraryScreen(a *App) *libraryScreen {
	l := &libraryScreen{app: a}
	loaded := func() {
		// Tests draw by hand: see Options.ManualRender.
		if !a.opts.ManualRender && l.redraw.CompareAndSwap(false, true) {
			fyne.Do(func() {
				l.redraw.Store(false)
				l.loaded()
			})
		}
	}
	l.covers = newRowCovers(loaded)
	l.disk = thumbCache{dir: a.opts.CoverCache}
	go l.disk.prune(time.Now())
	l.tagged = &tagCache{read: map[string]trackTags{}, pending: map[string]bool{}, loaded: loaded, slots: make(chan struct{}, 2)}
	l.search = newSearch(a, lang.SearchLibrary, func(string) { l.filter() })
	l.sortBy = newSelectField([]string{lang.Newest, lang.Name, byAlbum}, func(string) { l.filter() })
	// Keep anyway saves a take cut short or in low quality, and a take with
	// a pause fade, a low volume or a mute is marked: the filter hides those
	// files, or shows them alone to clean them up, from its dropdown. The
	// boxes start ticked without their callback, which needs the list: the
	// sort's, below, draws the list first.
	l.takes = map[string]*widget.Check{}
	boxes := container.NewVBox()
	for _, kind := range takeKinds {
		box := newMenuBox(kind, func(bool) { l.filter() })
		box.Checked = true
		l.takes[kind] = &box.Check
		boxes.Add(box)
	}
	l.kinds = newCheckSelect(boxes)
	l.kinds.Selected = l.takesLabel()
	// A select is as wide as its placeholder, which a choice made never
	// shows: the longest label fits.
	l.kinds.PlaceHolder = takeComplete + ", " + takeLowQuality + ", " + takeVolume
	rescan := newIconButton(lang.Rescan, theme.ViewRefreshIcon(), func() {
		a.noteAction("rescan the library")
		l.scan()
	})
	rescan.Importance = widget.LowImportance
	openFolder := newIconButton(lang.OpenFolder, theme.FolderOpenIcon(), func() {
		a.noteAction("open the library's folder")
		if l.folder != "" {
			_ = openPath(l.folder)
		}
	})
	openFolder.Importance = widget.LowImportance
	// The count names the folder, a long path: it gives way to the footer's
	// buttons as the window narrows.
	l.count = clipped("")
	l.count.Segments[0].(*widget.TextSegment).Style.ColorName = colorLabel
	a.maskPaths(l.count)
	l.hint = widget.NewLabel("")
	a.maskPaths(l.hint)
	l.empty = emptyState(lang.NoRecordingsYet, l.hint)
	l.list = newCardList(
		func() int { return len(l.rows) },
		func(id widget.ListItemID) string {
			if r := l.rows[id]; r.heading != "" {
				return "album " + r.heading
			}
			return l.rows[id].file.path
		},
		func() fyne.CanvasObject {
			// The title and the artists, as the player lists a track; or in
			// the Album view, an album's heading. A take Keep anyway saved,
			// or one with an issue, says which in a badge per mark in its
			// name: four at most, as Keep anyway marks a take partial or in
			// low quality, not both, and a pause fade, a low volume and a
			// mute each add their own.
			reveal, play, bin := newRowButton("", theme.SearchIcon()), newRowButton("", theme.MediaPlayIcon()), newRowButton("", theme.DeleteIcon())
			play.main = true
			badges := container.NewHBox()
			for range 4 {
				badges.Add(container.NewCenter(newBadge("", colorSkippedBadge, "", colorOnSkippedBadge)))
			}
			return container.NewStack(trackRow(2, container.NewHBox(badges,
				container.NewCenter(reveal), container.NewCenter(play), container.NewCenter(bin))), albumHeading())
		},
		func(id widget.ListItemID, o fyne.CanvasObject) {
			if id >= len(l.rows) {
				return
			}
			r := l.rows[id]
			stack := o.(*fyne.Container)
			box, heading := stack.Objects[0].(*fyne.Container), stack.Objects[1].(*fyne.Container)
			show(box, r.heading == "")
			show(heading, r.heading != "")
			if r.heading != "" {
				setAlbumHeading(heading, r.heading, r.note)
				return
			}
			f := r.file
			// Border layout: center first, then the leading and trailing parts.
			after := box.Objects[2].(*fyne.Container)
			title, artist := l.tags(f)
			marks, badges := takeBadges(f.rel), after.Objects[0].(*fyne.Container)
			show(badges, len(marks) > 0)
			if len(marks) > 0 {
				title = takeMarker.ReplaceAllString(title, "")
			}
			for i, o := range badges.Objects {
				show(o, i < len(marks))
				if i < len(marks) {
					o.(*fyne.Container).Objects[0].(*badge).set(marks[i], colorSkippedBadge, colorOnSkippedBadge)
				}
			}
			setTrackRow(box, l.cover(f).row, title, artist)
			path := f.path
			after.Objects[1].(*fyne.Container).Objects[0].(*rowButton).OnTapped = func() { l.app.noteAction("show a file in its folder"); _ = reveal(path) }
			after.Objects[2].(*fyne.Container).Objects[0].(*rowButton).OnTapped = func() { l.app.noteAction("play a file"); _ = openPath(path) }
			after.Objects[3].(*fyne.Container).Objects[0].(*rowButton).OnTapped = func() { l.app.noteAction("move a file to the trash"); l.trash(f) }
			box.Refresh()
		},
	)
	// SetSelected runs the callback, which needs the list and the count.
	l.sortBy.SetSelected(lang.Newest)
	// The search and the two dropdowns, as wide as each other, are square
	// white fields on the page, as in Settings.
	top := squareFields(container.NewBorder(nil, nil, nil, container.NewGridWithColumns(2, l.sortBy, l.kinds), l.search))
	// The files from one side of the window to the other, their count and
	// folder at the bottom, as the Record screen's session.
	l.root = inReadingOrder(inset(top), footerBar(l.count, container.NewHBox(rescan, openFolder)), nil, nil, container.NewStack(l.list, l.empty))
	return l
}

func (l *libraryScreen) content() fyne.CanvasObject { return l.root }

func (l *libraryScreen) render(s model.State) {
	dir, _ := s.Settings[settings.OutputDir.String()].(string)
	dir = settings.ExpandHome(dir)
	if dir != l.folder {
		l.folder = dir
		l.scan()
	}
}
