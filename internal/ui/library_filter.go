package ui

import (
	"fmt"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
)

// The Album sort, the kinds of file the filter ticks, and the heading of
// the files with no album.
const (
	byAlbum        = lang.Album
	takeComplete   = lang.Complete
	takePartial    = lang.Partial
	takeLowQuality = lang.LowQuality
	takeVolume     = lang.VolumeIssues
	noAlbum        = lang.NoAlbum
)

// takeKinds are the boxes of the filter. Complete, Partial and Low quality
// are kinds of take of their own: a take cut short, or one recorded from a
// poor format, which can still be the whole track. Every other mark, a
// pause fade, a low volume or a mute, is the player's volume going down
// and falls in Volume issues; its row's badges say which.
var takeKinds = []string{takeComplete, takePartial, takeLowQuality, takeVolume}

func (l *libraryScreen) filter() {
	q := strings.ToLower(strings.TrimSpace(l.search.Text))
	var shown []libraryFile
	for _, f := range l.all {
		if (q == "" || strings.Contains(strings.ToLower(f.rel), q)) && l.kept(f) {
			shown = append(shown, f)
		}
	}
	// The Album view keeps this order within each album.
	if l.sortBy.Selected == lang.Name || l.sortBy.Selected == byAlbum {
		sort.Slice(shown, func(i, j int) bool { return strings.ToLower(shown[i].rel) < strings.ToLower(shown[j].rel) })
	} else {
		sort.Slice(shown, func(i, j int) bool { return shown[i].modTime.After(shown[j].modTime) })
	}
	rows := make([]libraryRow, 0, len(shown))
	var unread []string
	if l.sortBy.Selected == byAlbum {
		rows, unread = l.albums(shown)
		shown = shown[:0]
		for _, r := range rows {
			if r.heading == "" {
				shown = append(shown, r.file)
			}
		}
	} else {
		for _, f := range shown {
			rows = append(rows, libraryRow{file: f})
		}
	}
	l.shown, l.rows, l.unread = shown, rows, unread
	if label := l.takesLabel(); l.kinds.Selected != label {
		l.kinds.Selected = label
		l.kinds.Refresh()
	}
	folder := settings.ShortHome(l.folder)
	setCaption(l.count, pluralFiles(len(shown), len(l.all), folder))
	l.list.Refresh()
	switch {
	case len(l.all) == 0:
		l.hint.SetText(fmt.Sprintf(lang.LibraryEmpty, folder))
		l.empty.Show()
	case len(shown) == 0 && q == "" && !slices.ContainsFunc(takeKinds, func(k string) bool { return l.takes[k].Checked }):
		l.hint.SetText(lang.TickAKind)
		l.empty.Show()
	case len(shown) == 0 && q == "" && !l.takes[takeComplete].Checked:
		l.hint.SetText(lang.NoTakesYet)
		l.empty.Show()
	case len(shown) == 0 && q == "":
		l.hint.SetText(lang.OnlyTakes)
		l.empty.Show()
	case len(shown) == 0:
		l.hint.SetText(fmt.Sprintf(lang.NothingMatches, l.search.Text))
		l.empty.Show()
	default:
		l.empty.Hide()
	}
	show(l.list, !l.empty.Visible())
}

// kept tells whether the filter keeps f: one of its kinds is ticked.
func (l *libraryScreen) kept(f libraryFile) bool {
	return slices.ContainsFunc(kindsOf(f.rel), func(k string) bool { return l.takes[k].Checked })
}

// takeMark is each mark the recorder adds to a take's title, in the order
// it adds them: Keep anyway's " (partial)" or " (low quality)", then
// " (pause fade)", " (low volume)" and " (muted)". The name template puts the title
// in the file's name, its spaces made underscores when the setting says
// so, with a number after it when the name was taken. The tags say so
// too, but are not read yet for most files, and the index of recorded
// tracks leaves these files out.
var takeMark = regexp.MustCompile(`(?i)\((partial|low[ _]quality|pause[ _]fade|low[ _]volume|muted)\)`)

// takeBadges are the badges of the file at path, one per mark in its name,
// in the recorder's order; none for a complete take.
func takeBadges(path string) []string {
	var out []string
	for _, m := range takeMark.FindAllStringSubmatch(filepath.Base(path), -1) {
		switch strings.ReplaceAll(strings.ToLower(m[1]), "_", " ") {
		case "partial":
			out = append(out, lang.Partial)
		case "low quality":
			out = append(out, lang.LowQuality)
		case "pause fade":
			out = append(out, lang.PauseFade)
		case "low volume":
			out = append(out, lang.LowVolume)
		case "muted":
			out = append(out, lang.Muted)
		}
	}
	return slices.Compact(out)
}

// kindsOf are the kinds of file the filter ticks for the file at path:
// Partial or Low quality for a take Keep anyway saved, Volume issues for
// one with any other mark, more than one for a take that is more than one,
// and Complete for one with none.
func kindsOf(path string) []string {
	var out []string
	for _, b := range takeBadges(path) {
		kind := takeVolume
		switch b {
		case lang.Partial:
			kind = takePartial
		case lang.LowQuality:
			kind = takeLowQuality
		}
		if !slices.Contains(out, kind) {
			out = append(out, kind)
		}
	}
	if len(out) == 0 {
		return []string{takeComplete}
	}
	return out
}

// takeMarker is a mark the recorder adds to a take's title, and the space
// before it: the row shows it in a badge instead.
var takeMarker = regexp.MustCompile(`(?i)[ _]\((partial|low[ _]quality|pause[ _]fade|low[ _]volume|muted)\)`)

// takesLabel says which kinds of file the filter shows.
func (l *libraryScreen) takesLabel() string {
	var ticked []string
	for _, kind := range takeKinds {
		if l.takes[kind].Checked {
			ticked = append(ticked, kind)
		}
	}
	switch len(ticked) {
	case 0:
		return lang.NoFiles
	case len(takeKinds):
		return lang.AllFiles
	}
	return strings.Join(ticked, ", ")
}

// loaded draws the rows again once covers or tags came in. In the Album
// view, the tags of a file that no album folder holds may name its album:
// the files are grouped again then, and only then, as grouping thousands
// of files for each cover would make scrolling stutter.
func (l *libraryScreen) loaded() {
	if l.sortBy.Selected == byAlbum && slices.ContainsFunc(l.unread, func(key string) bool {
		_, read := l.tagged.known(key)
		return read
	}) {
		l.filter()
		return
	}
	l.list.Refresh()
}

func pluralFiles(shown, all int, folder string) string {
	if folder == "" {
		return ""
	}
	switch {
	case shown == all && all == 1:
		return fmt.Sprintf(lang.OneFileIn, folder)
	case shown == all:
		return fmt.Sprintf(lang.FilesIn, all, folder)
	}
	return fmt.Sprintf(lang.SomeFilesIn, shown, all, folder)
}
