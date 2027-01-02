package ui

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"fyne.io/fyne/v2"
	"fyne.io/fyne/v2/widget"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// windowsFolder is a Windows recorder's output folder.
const windowsFolder = `C:\Users\listener\Music\Spytify`

// heldSession is a Windows recorder's session, with made-up titles: one
// track saved, four takes held for Keep anyway, each on its own row, and
// the track playing, captured at 48 kHz stereo in 32 bits.
func heldSession(t *testing.T, a *App, m *model.Model) {
	t.Helper()
	a.goos = "windows"
	m.SetConn(model.Connected, "")
	m.SetInfo(windowsInfo(proto.Check{ID: proto.CheckMediaSessions, Name: "Windows media sessions", OK: true, Detail: "reads what plays through the media session API"}))
	values := defaults()
	values["output.dir"] = windowsFolder
	m.SetSettings(values)
	m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
	m.Apply(event(t, proto.EventTargetState, proto.TargetStateEvent{Running: true, PID: 4242}))
	source := &proto.AudioSource{SampleRate: 48000, Channels: 2, Bits: 32}
	for i, tr := range []struct {
		artist, title, album string
		why                  proto.SkipReason
		recordedMs           int64
	}{
		{"Neon Harbor", "Midnight Ferry", "Harbor Lights", "", 0},
		{"Juno Vale", "Paper Lanterns", "Paper Lanterns", proto.SkipIncomplete, 74_000},
		{"Mara Quill", "Glass Orchard", "Orchard Songs", proto.SkipSeeked, 203_000},
		{"Copper Lanterns", "Hollow Moon", "Ember", proto.SkipIncomplete, 41_000},
		{"Ada Okoro", "Fast Forward", "Next in Line", proto.SkipIncomplete, 118_000},
	} {
		id := "s-00" + string(rune('1'+i))
		m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: id, Artist: tr.artist, Title: tr.title, Album: tr.album, LengthMs: 212_000 + int64(i)*9_000, CoverURL: generatedCover(t, i+1)}, Source: source}))
		if tr.why == "" {
			m.Apply(event(t, proto.EventTrackFinished, proto.TrackFinishedEvent{ID: id, Path: filepath.Join(windowsFolder, tr.artist, tr.title+".flac"), DurationMs: 212_000, Bytes: 24_600_000, Tagged: true, TaggedBy: "lastfm"}))
			continue
		}
		m.Apply(event(t, proto.EventTrackSkipped, proto.TrackSkippedEvent{ID: id, Reason: tr.why}))
		m.Apply(event(t, proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: id, Keepable: true, RecordedMs: tr.recordedMs}))
	}
	m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{ID: "s-006", Artist: "Marlow Keys", Title: "Rain on the Pier", Album: "Golden Hour", LengthMs: 236_000, CoverURL: generatedCover(t, 6)}, Source: source}))
	m.Apply(event(t, proto.EventLevel, proto.LevelEvent{PeakDBFS: -4, RMSDBFS: -15,
		Channels: []proto.ChannelLevel{{PeakDBFS: -4, RMSDBFS: -15}, {PeakDBFS: -5, RMSDBFS: -16}}}))
}

// freeOn makes every folder's disk have free bytes left, and keeps the
// folders asked.
func freeOn(t *testing.T, free int64) *[]string {
	t.Helper()
	var asked []string
	old := diskFree
	diskFree = func(dir string) (int64, bool) {
		asked = append(asked, dir)
		return free, true
	}
	t.Cleanup(func() { diskFree = old })
	return &asked
}

// noMacOSPaths fails when o shows a macOS path: a Windows picture must not.
func noMacOSPaths(t *testing.T, o fyne.CanvasObject) {
	t.Helper()
	for _, text := range texts(o) {
		if strings.Contains(text, "/Users/") || strings.Contains(text, "/Applications") || strings.Contains(text, ".app/") {
			t.Errorf("a macOS path in a Windows picture: %q", text)
		}
	}
}

// noneCut fails when a text under o is cut with an ellipsis.
func noneCut(t *testing.T, o fyne.CanvasObject) {
	t.Helper()
	for _, rt := range visible[*widget.RichText](o) {
		if got := shown(rt); strings.Contains(got, "…") {
			t.Errorf("%q shows cut: %q", rt.String(), got)
		}
	}
}

// Keep anyway's setting says, under its label, how long the takes held
// can play in all on the output folder's disk, at the format captured now,
// past the room the recording keeps; with no format known yet, it says how
// the takes wait. Its note is never cut at the window's default width.
func TestKeepAnywaySaysTheRoomItsDiskHas(t *testing.T) {
	asked := freeOn(t, 38_000_000_000)
	a, m, s := settingsApp(t)
	a.goos = "windows"
	values := defaults()
	values["output.dir"] = windowsFolder
	m.SetSettings(values)
	a.render()
	rule := lang.SettingTexts[settings.RecorderKeepableTakes.String()].Note
	if got := s.keepNote.String(); got != rule {
		t.Fatalf("with no format known, the note says %q, want %q", got, rule)
	}
	heldSession(t, a, m)
	a.showTab(tabSettings)
	a.render()
	if !slices.Contains(*asked, windowsFolder) {
		t.Errorf("free space asked of %q, not the output folder", *asked)
	}
	room := "38.0 GB free: ~27 h of 48 kHz stereo takes, 268.4 MB kept for recording"
	if got := s.keepNote.String(); got != room {
		t.Fatalf("the note says %q, want %q", got, room)
	}
	s.advanced["recording"].setOpen(true)
	relayout(s.scroll)
	drv := fyne.CurrentApp().Driver()
	row := s.fields[settings.RecorderKeepableTakes.String()].row
	s.scroll.ScrollToOffset(fyne.NewPos(0, drv.AbsolutePositionForObject(row).Y-drv.AbsolutePositionForObject(s.scroll).Y-160))
	if got := shown(s.keepNote); got != room {
		t.Errorf("the note shows %q, cut at the default width", got)
	}
	noneCut(t, row)
	noMacOSPaths(t, a.win.Content())
	// The picture finds the row as a search does, in its Advanced part.
	s.search.SetText("take")
	a.render()
	s.scroll.ScrollToTop()
	snapshot(t, a, "settings-keepable-takes-windows")
	s.search.SetText("")

	// Under an hour of room, it says minutes.
	freeOn(t, 1_000_000_000)
	a.render()
	if got, want := s.keepNote.String(), "1.0 GB free: ~31 min of 48 kHz stereo takes, 268.4 MB kept for recording"; got != want {
		t.Errorf("the note says %q, want %q", got, want)
	}
}

// offersKeepAnyway reports whether the Record list's row of take id shows
// Keep anyway.
func offersKeepAnyway(t *testing.T, a *App, id string) bool {
	t.Helper()
	a.render()
	r := a.screens[tabRecord].(*recordScreen)
	row := rowAt(r.list, slices.IndexFunc(r.rows, func(row model.Row) bool { return row.ID == id }))
	if row == nil {
		t.Fatalf("%s is not drawn", id)
	}
	track := row.content.(*fyne.Container).Objects[0].(*fyne.Container)
	keep := track.Objects[2].(*fyne.Container).Objects[1].(*fyne.Container)
	return keep.Visible() && keep.Objects[0].(*rowButton).Text == lang.KeepAnyway
}

// On Windows, the Record list shows each take held on its own row, with
// its own Keep anyway, none of them cut, and no macOS path.
func TestTheRecordListOffersKeepAnywayOnEachHeldRow(t *testing.T) {
	freeOn(t, 38_000_000_000)
	a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
	heldSession(t, a, m)
	a.render()
	for _, id := range []string{"s-002", "s-003", "s-004", "s-005"} {
		if !offersKeepAnyway(t, a, id) {
			t.Errorf("%s held shows no Keep anyway", id)
		}
	}
	if offersKeepAnyway(t, a, "s-001") {
		t.Error("the track saved offers Keep anyway")
	}
	r := a.screens[tabRecord].(*recordScreen)
	noneCut(t, r.list)
	noMacOSPaths(t, a.win.Content())
	// Tall enough for every row.
	a.win.Resize(fyne.NewSize(920, 760))
	a.render()
	snapshot(t, a, "record-held-takes-windows")
}
