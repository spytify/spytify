package ui

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/container"
	"fyne.io/fyne/v2/dialog"
	"fyne.io/fyne/v2/layout"
	"fyne.io/fyne/v2/storage"
	"fyne.io/fyne/v2/theme"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/core/naming"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/place"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// settingsScreen is one card per group of the validation table: the
// settings most people change, then the rest folded under Advanced in a
// greyer block. The player, which few people change, is the App card's
// advanced part.
type settingsScreen struct {
	app      *App
	root     fyne.CanvasObject
	search   *keyEntry
	sections *fyne.Container
	scroll   *container.Scroll

	fields    map[string]*field
	rendering bool
	// example shows, at the end of the file name template's block, the
	// file a sample track gets with the output settings as they are.
	example  *widget.RichText
	template *settings.Def
	// unknown names, under the template as it is typed, the {names} that
	// are not placeholders: saving leaves them out.
	unknown *widget.RichText
	// trayNote is Minimize to tray's note, which says why instead while
	// closing quits with it on (App.trayNote).
	trayNote *widget.RichText
	tray     *settings.Def
	// keepNote is Keep anyway's note, which says the room the output
	// folder's disk has for takes once a format was captured
	// (keepableNote).
	keepNote *widget.RichText
	player   *playerCard
	// advanced remembers which Advanced parts the user opened.
	advanced  map[string]*fold
	open      map[string]bool
	lastQuery string
}

type field struct {
	def   *settings.Def
	set   func(v any)
	input fyne.CanvasObject
	// row is the label on the left of the input, as a card shows it.
	row fyne.CanvasObject
}

func newSettingsScreen(a *App) *settingsScreen {
	s := &settingsScreen{app: a, fields: map[string]*field{}, advanced: map[string]*fold{}, open: map[string]bool{}}
	s.search = newSearch(a, lang.SearchSettings, func(string) { s.layout() })
	s.sections = container.New(layout.NewCustomPaddedVBoxLayout(theme.Padding() * 3))
	// The cards off the window's sides, the scroll bar at its edge, as the
	// Record screen's and the Library's.
	pad := theme.Padding()
	s.scroll = container.NewVScroll(container.New(layout.NewCustomPaddedLayout(pad, pad*2, pad*2, pad*2), s.sections))
	s.player = newPlayerCard(a)
	s.player.relayout = func() { relayout(s.scroll) }
	for i := range settings.Table {
		d := &settings.Table[i]
		s.fields[d.Key] = s.newField(d)
	}
	s.layout()
	// The search sits as the Library's does.
	search := inset(squareFields(s.search))
	// Lighter shadows at the scrolled edges, as in the cards.
	s.root = inReadingOrder(search, nil, nil, nil, newThemed(s.scroll, cardTheme{}))
	return s
}

func (s *settingsScreen) content() fyne.CanvasObject { return s.root }

// groups in table order.
func groups() []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range settings.Table {
		if !seen[d.Group] {
			seen[d.Group] = true
			out = append(out, d.Group)
		}
	}
	return out
}

func matches(q string, d settings.Def) bool {
	w := model.SettingWords(d)
	return q == "" || strings.Contains(strings.ToLower(w.Label), q) || strings.Contains(d.Key, q) ||
		strings.Contains(strings.ToLower(strings.Join(w.Choices, " ")), q)
}

// playerWords are the player card's labels, which the search matches as
// it matches a setting's.
var playerWords = strings.ToLower(strings.Join([]string{lang.PlayerProcess, lang.BundleID, lang.MPRISName, lang.LaunchCommand}, " "))

func (s *settingsScreen) layout() {
	q := strings.ToLower(strings.TrimSpace(s.search.Text))
	// Remember what the user opened, not what a search opened.
	if s.lastQuery == "" {
		for g, acc := range s.advanced {
			s.open[g] = acc.open
		}
	}
	s.lastQuery = q
	s.advanced = map[string]*fold{}
	var sections []fyne.CanvasObject
	for _, g := range groups() {
		var main, adv []fyne.CanvasObject
		var keys []string
		for _, d := range settings.Table {
			if d.Group != g || !matches(q, d) {
				continue
			}
			if d.Advanced {
				adv = append(adv, s.fields[d.Key].row)
			} else {
				main = append(main, s.fields[d.Key].row)
			}
			keys = append(keys, d.Key)
		}
		player := g == "app" && (q == "" || strings.Contains(playerWords, q))
		if len(keys) == 0 && !player {
			continue
		}
		var block []fyne.CanvasObject
		if player {
			block = append(block, s.player.box)
		}
		block = lines(append(block, adv...))
		// The example follows the settings that make it.
		if s.template != nil && s.template.Group == g && len(adv) > 0 {
			block = append(block, s.example)
		}
		rows := main
		if len(block) > 0 {
			acc := newFold(lang.Advanced, newBlock(block...))
			if q != "" || s.open[g] {
				acc.setOpen(true)
			}
			s.advanced[g] = acc
			rows = append(rows, acc)
		}
		sections = append(sections, newCard(s.header(g, keys), indent(lines(rows)...)))
	}
	s.sections.Objects = sections
	s.sections.Refresh()
}

func (s *settingsScreen) header(group string, keys []string) fyne.CanvasObject {
	if len(keys) == 0 {
		return sectionTitle(lang.SettingGroups[group])
	}
	reset := newIconButton(lang.Reset, theme.HistoryIcon(), func() {
		s.app.noteAction("reset " + group)
		s.resetKeys(keys)
	})
	reset.Importance = widget.LowImportance
	return container.NewBorder(nil, nil, sectionTitle(lang.SettingGroups[group]), reset)
}

// sectionTitle is a card's title, the strongest text of the screen.
func sectionTitle(text string) *widget.RichText {
	return widget.NewRichText(&widget.TextSegment{Text: text, Style: widget.RichTextStyle{
		ColorName: colorTitle,
		SizeName:  theme.SizeNameSubHeadingText,
		TextStyle: fyne.TextStyle{Bold: true},
		Inline:    true,
	}})
}

// newCard is a settings section on the page, square: its title, then its
// rows.
func newCard(objs ...fyne.CanvasObject) fyne.CanvasObject {
	pad := theme.Padding()
	box := newPanel(colorCard, colorCardLine, 0, fyne.NewSize(pad*3, pad*2), container.NewVBox(objs...))
	return newThemed(box, cardTheme{input: colorCardInput, surface: colorCard})
}

// newBlock holds a card's advanced settings: square too, greyer, in smaller
// text.
func newBlock(objs ...fyne.CanvasObject) fyne.CanvasObject {
	pad := theme.Padding()
	box := newPanel(colorAdvanced, "", 0, fyne.NewSize(pad*3, pad), container.NewVBox(objs...))
	return newThemed(box, cardTheme{input: colorAdvancedInput, surface: colorAdvanced, small: true})
}

// indent sets a card's rows in from its title.
func indent(objs ...fyne.CanvasObject) fyne.CanvasObject {
	return container.New(layout.NewCustomPaddedLayout(0, 0, theme.Padding()*3, 0), container.NewVBox(objs...))
}

// lines puts a thin line between rows.
func lines(rows []fyne.CanvasObject) []fyne.CanvasObject {
	var out []fyne.CanvasObject
	for i, r := range rows {
		if i > 0 {
			out = append(out, widget.NewSeparator())
		}
		out = append(out, r)
	}
	return out
}

// settingRow is a setting's label, with under beneath it when set, on the
// left of its control.
func settingRow(label string, control, under fyne.CanvasObject) fyne.CanvasObject {
	var left fyne.CanvasObject = widget.NewRichText(&widget.TextSegment{Text: label, Style: widget.RichTextStyle{ColorName: colorLabel, Inline: true}})
	if under != nil {
		left = container.New(layout.NewCustomPaddedVBoxLayout(0), left, under)
	}
	return container.New(rowLayout{}, left, control)
}

// rowLayout puts a label on the left and a control against the right
// edge. Switches and buttons keep their size; other controls share one
// width, so they line up down a card.
type rowLayout struct{}

const minControlWidth = 240

func natural(control fyne.CanvasObject) bool {
	switch control.(type) {
	case *toggle, *button:
		return true
	}
	return false
}

func (rowLayout) MinSize(objs []fyne.CanvasObject) fyne.Size {
	label, control := objs[0].MinSize(), objs[1].MinSize()
	w := control.Width
	if !natural(objs[1]) {
		w = fyne.Max(w, minControlWidth)
	}
	pad := theme.Padding()
	return fyne.NewSize(label.Width+pad*4+w, fyne.Max(label.Height, control.Height)+pad*2)
}

func (rowLayout) Layout(objs []fyne.CanvasObject, size fyne.Size) {
	label, control := objs[0], objs[1]
	gap := theme.Padding() * 4
	lm, cm := label.MinSize(), control.MinSize()
	w := cm.Width
	if !natural(control) {
		w = fyne.Max(cm.Width, fyne.Min(fyne.Max(minControlWidth, size.Width*0.45), size.Width-lm.Width-gap))
	}
	control.Resize(fyne.NewSize(w, cm.Height))
	control.Move(fyne.NewPos(size.Width-w, (size.Height-cm.Height)/2))
	label.Resize(fyne.NewSize(size.Width-w-gap, lm.Height))
	label.Move(fyne.NewPos(0, (size.Height-lm.Height)/2))
}

func (s *settingsScreen) resetKeys(keys []string) {
	s.app.calls.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		for _, k := range keys {
			if err := s.app.link.Do(ctx, proto.MethodSettingsReset, proto.SettingsResetParams{Prefix: k}, nil); err != nil {
				fyne.Do(func() { s.app.showError(err) })
				return
			}
		}
	})
}

// apply sends one value; a rejection is shown and the field goes back to
// the value the core has.
func (s *settingsScreen) apply(key string, v any) {
	if s.rendering {
		return
	}
	s.app.calls.Go(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		values := map[string]any{key: v}
		maps.Copy(values, offWith(key, v))
		var res proto.SettingsSetResult
		err := s.app.link.Do(ctx, proto.MethodSettingsSet, proto.SettingsSetParams{Values: values}, &res)
		if err == nil && res.Rejected[key] != "" {
			err = fmt.Errorf("%s: %s", model.SettingWords(*s.fields[key].def).Label, res.Rejected[key])
		}
		if err != nil {
			fyne.Do(func() {
				s.app.showError(err)
				s.render(s.app.m.Snapshot())
			})
		}
	})
}

// offWith is what a value turns off with it: the switches about tracks
// already recorded mean something only while such tracks are skipped, so
// Suffix or Overwrite turns them off, and they stay off once Skip is back.
func offWith(key string, v any) map[string]any {
	if key != settings.RecorderDuplicates.String() || v == string(settings.DuplicatesSkip) {
		return nil
	}
	return map[string]any{settings.RecorderSkipDuplicatesForward.String(): false, settings.RecorderStopAtRecorded.String(): false}
}

func (s *settingsScreen) newField(d *settings.Def) *field {
	f := &field{def: d}
	key := d.Key
	// under goes below the label, in the same row.
	var under fyne.CanvasObject
	switch d.Kind {
	case settings.KindBool:
		t := newToggle(func(b bool) { s.apply(key, b) })
		f.set = func(v any) { b, _ := v.(bool); t.SetOn(b) }
		f.input = t
	case settings.KindEnum, settings.KindIntEnum:
		opts := d.Enum
		if d.Kind == settings.KindIntEnum {
			opts = nil
			for _, n := range d.Ints {
				opts = append(opts, strconv.FormatInt(n, 10))
			}
		}
		// The list shows a choice's words, the setting keeps its value.
		shown := opts
		if choices := model.SettingWords(*d).Choices; len(choices) == len(opts) {
			shown = choices
		}
		swap := func(s string, from, to []string) string {
			for i, x := range from {
				if x == s {
					return to[i]
				}
			}
			return s
		}
		sel := newSelectField(shown, func(c string) { s.apply(key, swap(c, shown, opts)) })
		// Fyne's select refreshes, and calls OnChanged, even for the
		// choice it shows: only a new one is set (#840).
		f.set = func(v any) {
			if want := swap(fmt.Sprint(number(v)), opts, shown); sel.Selected != want {
				sel.SetSelected(want)
			}
		}
		f.input = sel
	case settings.KindPath:
		e := newApplyEntry(s.app, func(v string) { s.apply(key, v) })
		browse := newIconButton("", theme.FolderOpenIcon(), func() {
			pick := dialog.NewFolderOpen(func(u fyne.ListableURI, err error) {
				if err == nil && u != nil {
					e.SetText(u.Path())
					s.apply(key, u.Path())
				}
			}, s.app.win)
			if start := startFolder(e.Text); start != nil {
				pick.SetLocation(start)
			}
			pick.Resize(pickerSize)
			s.app.unpictured++
			pick.SetOnClosed(func() { s.app.unpictured-- })
			pick.Show()
			// Fyne centres the picker at its own size before growing it.
			if top := s.app.win.Canvas().Overlays().Top(); top != nil {
				top.Refresh()
			}
			closesOnEscape(s.app.win, pick.Hide)
		})
		s.app.maskAlways(e)
		f.set = func(v any) {
			if str, _ := v.(string); !s.focused(e) {
				e.show(str)
			}
		}
		f.input = container.NewBorder(nil, nil, nil, browse, e)
	default:
		e := newApplyEntry(s.app, func(v string) { s.apply(key, v) })
		if d.Kind == settings.KindTemplate {
			s.example = widget.NewRichText(&widget.TextSegment{Style: widget.RichTextStyle{ColorName: colorSubtle, Inline: true}})
			s.example.Truncation = fyne.TextTruncateEllipsis
			s.template = d
			s.unknown = widget.NewRichText(&widget.TextSegment{Style: widget.RichTextStyle{ColorName: theme.ColorNameError, SizeName: theme.SizeNameCaptionText, Inline: true}})
			s.unknown.Truncation = fyne.TextTruncateEllipsis
			s.unknown.Hide()
			e.OnChanged = s.showUnknown
		}
		f.set = func(v any) {
			if !s.focused(e) {
				e.show(fmt.Sprint(number(v)))
			}
		}
		f.input = e
	}
	control := f.input
	if d.Kind == settings.KindTemplate {
		control = container.New(layout.NewCustomPaddedVBoxLayout(0), f.input, s.unknown)
	}
	words := model.SettingWords(*d)
	if words.Note != "" {
		under = settingNote(words.Note)
	}
	if key == settings.AppMinimizeToTray.String() {
		s.tray, s.trayNote = d, settingNote(words.Note)
		under = s.trayNote
	}
	if key == settings.RecorderKeepableTakes.String() {
		s.keepNote = settingNote(words.Note)
		under = s.keepNote
	}
	f.row = settingRow(words.Label, control, under)
	return f
}

// settingNote is a line under a setting's label.
func settingNote(text string) *widget.RichText {
	note := widget.NewRichText(&widget.TextSegment{Text: text, Style: widget.RichTextStyle{ColorName: colorSubtle, SizeName: theme.SizeNameCaptionText, Inline: true}})
	note.Truncation = fyne.TextTruncateEllipsis
	return note
}

// showUnknown names, under the template, the {names} in text that are not
// placeholders, or hides the line when there are none.
func (s *settingsScreen) showUnknown(text string) {
	names := settings.UnknownPlaceholders(text)
	if len(names) > 0 {
		text := lang.NotAPlaceholder
		if len(names) > 1 {
			text = lang.NotPlaceholders
		}
		setCaption(s.unknown, fmt.Sprintf(text, strings.Join(names, ", ")))
	}
	if shown := len(names) > 0; shown != s.unknown.Visible() {
		if shown {
			s.unknown.Show()
		} else {
			s.unknown.Hide()
		}
		// The row lays the line out under the template, though its height
		// may not change; the screen follows if it does.
		if f, ok := s.fields[s.template.Key]; ok {
			f.row.Refresh()
		}
		if s.scroll != nil {
			relayout(s.scroll)
		}
	}
}

// applyEntry sends its text on Enter or when it loses focus, if it changed.
type applyEntry struct {
	keyEntry
	shown string
	done  func(string)
}

func newApplyEntry(a *App, done func(string)) *applyEntry {
	e := &applyEntry{keyEntry: keyEntry{app: a}, done: done}
	e.ExtendBaseWidget(e)
	e.OnSubmitted = func(string) { e.submit() }
	return e
}

// show shows text, as the recorder has it. The screen shows every setting
// again at each recorder event, and Fyne's SetText lays the field out and
// forgets its undo history even for the text it holds: only new text is
// set (#840).
func (e *applyEntry) show(text string) {
	e.shown = text
	if e.Text != text {
		e.SetText(text)
	}
}

func (e *applyEntry) submit() {
	if e.Text != e.shown {
		e.shown = e.Text
		e.done(e.Text)
	}
}

func (e *applyEntry) FocusLost() {
	e.Entry.FocusLost()
	e.submit()
}

// number prints JSON numbers without a decimal point when they are whole.
func number(v any) any {
	if f, ok := v.(float64); ok && f == float64(int64(f)) {
		return int64(f)
	}
	return v
}

func (s *settingsScreen) render(st model.State) {
	s.rendering = true
	defer func() { s.rendering = false }()
	for key, f := range s.fields {
		if v, ok := st.Settings[key]; ok && f.set != nil {
			f.set(v)
		}
	}
	// FLAC and WAV are lossless: a bitrate means nothing for them.
	if sel, ok := s.fields[settings.EncodeBitrateKbps.String()].input.(*selectField); ok {
		format, _ := st.Settings[settings.EncodeFormat.String()].(string)
		if p, ok := encode.PresetFor(format); ok && !p.Lossy {
			sel.Disable()
		} else {
			sel.Enable()
		}
	}
	if s.example != nil {
		setCaption(s.example, fmt.Sprintf(lang.Example, exampleName(st.Settings)))
	}
	// The counter's settings mean something only with the counter prefix.
	prefix, _ := st.Settings[settings.OutputPrefix.String()].(string)
	s.enable(settings.OutputCounterNext, settings.Prefix(prefix) == settings.PrefixCounter)
	s.enable(settings.OutputCounterWidth, settings.Prefix(prefix) == settings.PrefixCounter)
	// Only a skipped track is already recorded, to skip past or to stop at:
	// with Suffix or Overwrite, both switches are off and cannot be turned
	// on.
	duplicates, _ := st.Settings[settings.RecorderDuplicates.String()].(string)
	skip := settings.Duplicates(duplicates) == settings.DuplicatesSkip
	for _, k := range []settings.Key{settings.RecorderSkipDuplicatesForward, settings.RecorderStopAtRecorded} {
		s.enable(k, skip)
		if f, ok := s.fields[k.String()]; ok && !skip {
			if tg, ok := f.input.(*toggle); ok {
				tg.SetOn(false)
			}
		}
	}
	note := s.app.trayNote()
	if note == "" {
		note = model.SettingWords(*s.tray).Note
	}
	setCaption(s.trayNote, note)
	setCaption(s.keepNote, keepableNote(st))
	s.player.render(st)
}

// diskFree reports the free space of a folder's disk; tests replace it.
var diskFree = place.FreeBytes

// keepableNote is Keep anyway's note. Once a format was captured, it says
// how long the takes held can play in all, at that format, before the
// output folder's disk is left with only the room the recording needs,
// where the oldest goes first; before, it says how the takes wait.
func keepableNote(st model.State) string {
	dir, _ := st.Settings[settings.OutputDir.String()].(string)
	free, ok := diskFree(settings.ExpandHome(dir))
	r, known := st.Source()
	if !ok || !known {
		return lang.SettingTexts[settings.RecorderKeepableTakes.String()].Note
	}
	perSecond := int64(r.SourceRate * r.SourceChannels * r.SourceBits / 8)
	left := max(free-place.MinFreeBytes, 0) / perSecond
	room := fmt.Sprintf(lang.RoomHours, left/3600)
	if left < 3600 {
		room = fmt.Sprintf(lang.RoomMinutes, left/60)
	}
	parts := sourceParts(r.SourceRate, r.SourceChannels)
	return fmt.Sprintf(lang.KeepableRoom, fmtBytes(free), room, parts[0]+" "+strings.ToLower(parts[1]), fmtBytes(place.MinFreeBytes))
}

// enable turns a setting's input on or off.
func (s *settingsScreen) enable(key settings.Key, on bool) {
	f, ok := s.fields[key.String()]
	if !ok {
		return
	}
	if d, ok := f.input.(fyne.Disableable); ok {
		if on {
			d.Enable()
		} else {
			d.Disable()
		}
	}
}

// exampleName is the path a sample track gets with the output settings in
// v, a default standing in for any missing.
func exampleName(v map[string]any) string {
	get := func(key settings.Key) any {
		if x, ok := v[key.String()]; ok {
			return number(x)
		}
		if d, ok := settings.Lookup(key.String()); ok {
			return d.Default
		}
		return nil
	}
	str := func(key settings.Key) string { s, _ := get(key).(string); return s }
	on := func(key settings.Key) bool { b, _ := get(key).(bool); return b }
	whole := func(key settings.Key) int64 { n, _ := get(key).(int64); return n }
	p, _ := encode.PresetFor(str(settings.EncodeFormat))
	return naming.Example(naming.Options{
		GroupBy:         settings.GroupBy(str(settings.OutputGroupBy)),
		Prefix:          settings.Prefix(str(settings.OutputPrefix)),
		Underscores:     on(settings.OutputUnderscores),
		Template:        str(settings.OutputTemplate),
		CounterWidth:    int(whole(settings.OutputCounterWidth)),
		ASCII:           on(settings.OutputAsciiFilenames),
		ArtistSeparator: str(settings.TagsArtistSeparator),
		Extension:       p.Extension,
	}, whole(settings.OutputCounterNext))
}

// focused reports whether the user is typing in o; render leaves it alone.
func (s *settingsScreen) focused(o fyne.Focusable) bool {
	return s.app.win.Canvas().Focused() == o
}

// playerCard edits the SPYTIFY_TARGET_* variables in the user's .env file,
// saving each change as the other settings do. The daemon reads them only
// when it starts, so after a change the card offers to restart it.
type playerCard struct {
	app     *App
	box     fyne.CanvasObject
	process *applyEntry
	bundle  *applyEntry
	mpris   *applyEntry
	launch  *applyEntry
	notice  fyne.CanvasObject
	filled  bool
	// pending is set from a saved change until spytifyd restarts.
	pending bool
	// relayout lays out the screen showing the card once the notice
	// showed or hid.
	relayout func()
}

func newPlayerCard(a *App) *playerCard {
	p := &playerCard{app: a, relayout: func() {}}
	entry := func(placeholder string) *applyEntry {
		e := newApplyEntry(a, func(string) { p.save() })
		e.SetPlaceHolder(placeholder)
		return e
	}
	p.process = entry(lang.PlayerProcessHint)
	p.bundle = entry(lang.BundleIDHint)
	p.mpris = entry(lang.MPRISNameHint)
	p.launch = entry(lang.LaunchCommandHint)
	rows := []fyne.CanvasObject{settingRow(lang.PlayerProcess, p.process, nil)}
	switch runtime.GOOS {
	case "darwin":
		rows = append(rows, settingRow(lang.BundleID, p.bundle, nil))
	case "linux":
		rows = append(rows, settingRow(lang.MPRISName, p.mpris, nil))
	}
	rows = append(rows, settingRow(lang.LaunchCommand, p.launch, nil))
	restart := newIconButton(lang.RestartRecorder, theme.ViewRefreshIcon(), p.restart)
	note := widget.NewRichText(&widget.TextSegment{Text: lang.PlayerSaved, Style: widget.RichTextStyle{ColorName: colorSubtle, Inline: true}})
	p.notice = container.New(rowLayout{}, note, restart)
	p.notice.Hide()
	p.box = container.NewVBox(append(lines(rows), p.notice)...)
	// Until the daemon answers, show what this process would start it with.
	t := target.Load().Target
	p.process.show(strings.Join(t.ProcessNames, ","))
	p.bundle.show(t.BundleID)
	p.mpris.show(os.Getenv("SPYTIFY_TARGET_MPRIS"))
	p.launch.show(t.Launch)
	return p
}

func (p *playerCard) render(s model.State) {
	p.showNotice(p.pending && s.Conn == model.Connected)
	if p.filled || !s.HaveInfo {
		return
	}
	p.filled = true
	p.process.show(s.Info.Target.Process)
	p.bundle.show(s.Info.Target.BundleID)
	p.launch.show(s.Info.Target.Launch)
	if mprisName := s.Info.Target.MPRIS; mprisName != "" && !strings.Contains(mprisName, ",") && mprisName != "org.mpris.MediaPlayer2."+strings.ToLower(s.Info.Target.Process) {
		p.mpris.show(mprisName)
	}
}

func (p *playerCard) showNotice(on bool) {
	if on == p.notice.Visible() {
		return
	}
	if on {
		p.notice.Show()
	} else {
		p.notice.Hide()
	}
	p.relayout()
}

func (p *playerCard) save() {
	values := map[string]string{
		"SPYTIFY_TARGET_PROCESS":   p.process.Text,
		"SPYTIFY_TARGET_BUNDLE_ID": p.bundle.Text,
		"SPYTIFY_TARGET_MPRIS":     p.mpris.Text,
		"SPYTIFY_TARGET_LAUNCH":    p.launch.Text,
	}
	if strings.TrimSpace(values["SPYTIFY_TARGET_PROCESS"]) == "" {
		p.app.showError(errors.New(lang.PlayerRequired))
		return
	}
	p.app.noteAction("save the player")
	if err := target.SaveUserTarget(values); err != nil {
		p.app.showError(err)
		return
	}
	p.pending = true
	p.showNotice(p.app.last.Conn == model.Connected)
}

func (p *playerCard) restart() {
	p.app.noteAction("restart spytifyd for the player")
	restart := func() {
		p.app.calls.Go(func() {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if p.app.link.Do(ctx, proto.MethodCoreShutdown, nil, nil) == nil {
				time.Sleep(time.Second)
			}
			err := p.app.link.StartDaemon()
			fyne.Do(func() {
				p.filled = false
				if err != nil {
					p.app.showError(err)
					return
				}
				p.pending = false
				p.showNotice(false)
			})
		})
	}
	if p.app.last.Recording() {
		ask(p.app.win, lang.RestartRecorderAsk, lang.RestartStopsSession, func(ok bool) {
			if ok {
				restart()
			}
		})
		return
	}
	restart()
}

// pickerSize is the folder picker's size: a third larger than Fyne's, room
// for six columns of folders and the whole sidebar. A smaller window
// shrinks it.
var pickerSize = fyne.NewSize(680, 480)

// startFolder is where the folder picker opens: the folder path names or,
// when it is gone, the nearest folder above it that exists, which for a
// USB key that is not plugged in is the folder the drives are in.
func startFolder(path string) fyne.ListableURI {
	p := settings.ExpandHome(strings.TrimSpace(path))
	if p == "" {
		return nil
	}
	for {
		if st, err := os.Stat(p); err == nil && st.IsDir() {
			l, err := storage.ListerForURI(storage.NewFileURI(p))
			if err != nil {
				return nil
			}
			return l
		}
		up := filepath.Dir(p)
		if up == p {
			return nil
		}
		p = up
	}
}
