package meta

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// The Windows poller gives the macOS poller's shape; the tracker reads it
// with lengths in milliseconds and keeps the cover saved to a file.
func TestSMTCPollLines(t *testing.T) {
	k := &pollTracker{unit: "ms"}
	evs := k.next(poll(t, `{"running":true,"state":"playing","position":12.5,"track":{"id":null,"name":"Song","artist":"Artist","album":"Album","albumArtist":"Artist","duration":184864,"trackNumber":3,"artworkUrl":"file:///C:/Users/u/AppData/Local/Temp/spytify-cover-1"}}`))
	if len(evs) != 2 || evs[0].Kind != TrackChanged {
		t.Fatalf("first poll = %+v", evs)
	}
	got := evs[0].Track
	if got.Title != "Song" || got.LengthMs != 184864 || got.TrackNumber != 3 || got.ArtURL != "file:///C:/Users/u/AppData/Local/Temp/spytify-cover-1" || got.ID != "" {
		t.Fatalf("track = %+v", got)
	}
	if evs := k.next(poll(t, `{"running":false}`)); len(evs) != 1 || evs[0].Kind != PlayerGone {
		t.Fatalf("session gone = %+v", evs)
	}
}

// fakeSMTC answers each read with the next session, then the last one,
// and each control with the next answer.
type fakeSMTC struct {
	mu       sync.Mutex
	reads    []fakeRead
	replies  []error
	names    [][]string
	controls []proto.PlayerCmd
	answer   error
	// sessions are the app ids apps gives, or appsErr.
	sessions []string
	appsErr  error
}

type fakeRead struct {
	s   *smtcSession
	err error
}

func (f *fakeSMTC) session(names []string) (*smtcSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, names)
	r := f.reads[0]
	if len(f.reads) > 1 {
		f.reads = f.reads[1:]
	}
	return r.s, r.err
}

func (f *fakeSMTC) control(names []string, cmd proto.PlayerCmd) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.names = append(f.names, names)
	f.controls = append(f.controls, cmd)
	err := f.replies[0]
	f.replies = f.replies[1:]
	return err
}

func (f *fakeSMTC) answers() error { return f.answer }

func (f *fakeSMTC) apps() ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sessions, f.appsErr
}

func useSMTC(t *testing.T, f *fakeSMTC) {
	t.Helper()
	old := openSMTC
	openSMTC = func() (smtcAPI, error) { return f, nil }
	t.Cleanup(func() { openSMTC = old })
}

// thumbnail counts its reads.
type thumbnail struct {
	data  []byte
	err   error
	reads int
}

func (th *thumbnail) read() ([]byte, error) {
	th.reads++
	return th.data, th.err
}

// coverPath is the file a cover URL names: file:///C:/... on Windows.
func coverPath(t *testing.T, raw string) string {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "file" {
		t.Fatalf("cover URL %q: %v", raw, err)
	}
	p := u.Path
	if runtime.GOOS == "windows" {
		p = strings.TrimPrefix(p, "/")
	}
	return filepath.FromSlash(p)
}

// A read gives the poll the script gave: the state, the position moved on
// since the player's last report while it plays, the track, and its
// thumbnail saved to a file once per track.
func TestSMTCPollerReadsTheSession(t *testing.T) {
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	first := &thumbnail{data: []byte("cover one")}
	song := func(title string, th *thumbnail) *smtcSession {
		s := &smtcSession{
			Status: "playing", Position: 1500 * time.Millisecond, Updated: now.Add(-500 * time.Millisecond),
			Length: 184864*time.Millisecond + 400*time.Microsecond, Title: title, Artist: "Artist", Album: "Album", AlbumArtist: "Artist", TrackNumber: 3,
		}
		if th != nil {
			s.Thumbnail = th.read
		}
		return s
	}
	var p smtcPoller
	api := &fakeSMTC{reads: []fakeRead{{s: song("Song", first)}}}
	got := p.poll(api, []string{"player"}, now)
	if !got.Running || got.State != "playing" || got.Position == nil || *got.Position != 2 || got.Error != "" {
		t.Fatalf("poll = %+v", got)
	}
	tr := got.Track
	if tr == nil || tr.Name != "Song" || tr.Artist != "Artist" || tr.Album != "Album" || tr.AlbumArtist != "Artist" || tr.TrackNumber != 3 || tr.Duration == nil || *tr.Duration != 184864 {
		t.Fatalf("track = %+v", tr)
	}
	firstFile := coverPath(t, tr.ArtworkURL)
	t.Cleanup(func() { os.Remove(firstFile) })
	if data, err := os.ReadFile(firstFile); err != nil || string(data) != "cover one" {
		t.Fatalf("cover file holds %q: %v", data, err)
	}
	if got := p.poll(api, []string{"player"}, now); got.Track.ArtworkURL != tr.ArtworkURL || first.reads != 1 {
		t.Fatalf("second poll read the cover %d times, URL %q", first.reads, got.Track.ArtworkURL)
	}

	// The next track's cover replaces the file; one that cannot be read
	// is said once and not tried again for that track.
	broken := &thumbnail{err: errors.New("access denied")}
	api.reads = []fakeRead{{s: song("Next", broken)}}
	got = p.poll(api, []string{"player"}, now)
	if got.Error != "cover: access denied" || got.Track.ArtworkURL != "" || got.Track.Name != "Next" {
		t.Fatalf("broken cover poll = %+v", got)
	}
	if _, err := os.Stat(firstFile); !os.IsNotExist(err) {
		t.Errorf("the first cover is still there: %v", err)
	}
	if got = p.poll(api, []string{"player"}, now); got.Error != "" || broken.reads != 1 {
		t.Fatalf("the broken cover was read %d times; poll %+v", broken.reads, got)
	}

	// Paused, the position is the player's own; no title, no track.
	api.reads = []fakeRead{{s: &smtcSession{Status: "paused", Position: 3 * time.Second, Updated: now.Add(-time.Hour)}}}
	if got = p.poll(api, []string{"player"}, now); got.State != "paused" || *got.Position != 3 || got.Track != nil {
		t.Fatalf("paused poll = %+v", got)
	}
	// A read that fails after finding the session keeps what it read.
	api.reads = []fakeRead{{s: &smtcSession{Status: "paused"}, err: errors.New("properties: busy")}}
	if got = p.poll(api, []string{"player"}, now); !got.Running || got.Error != "properties: busy" {
		t.Fatalf("partial poll = %+v", got)
	}
	api.reads = []fakeRead{{err: errors.New("no manager")}}
	if got = p.poll(api, []string{"player"}, now); got.Running || got.Error != "no manager" {
		t.Fatalf("failed poll = %+v", got)
	}
	api.reads = []fakeRead{{}}
	if got = p.poll(api, []string{"player"}, now); got.Running || got.Error != "" {
		t.Fatalf("no session poll = %+v", got)
	}
}

// Watch turns the reads into events and logs a read's error once.
func TestSMTCWatchReadsTheSession(t *testing.T) {
	song := func(status string, err error) fakeRead {
		return fakeRead{s: &smtcSession{Status: status, Position: time.Second, Length: 3 * time.Minute, Title: "Song", Artist: "Artist", Album: "Album"}, err: err}
	}
	api := &fakeSMTC{reads: []fakeRead{
		song("playing", nil),
		song("playing", errors.New("cover: access denied")),
		song("playing", errors.New("cover: access denied")),
		song("paused", nil),
		{},
	}}
	useSMTC(t, api)
	m := NewSMTC()
	m.Interval = time.Millisecond
	var mu sync.Mutex
	var logged []string
	m.Logf = func(f string, a ...any) {
		mu.Lock()
		defer mu.Unlock()
		logged = append(logged, fmt.Sprintf(f, a...))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	timeout := time.After(10 * time.Second)
	for done := false; !done; {
		select {
		case e := <-events:
			got = append(got, e)
			done = e.Kind == PlayerGone
		case <-timeout:
			t.Fatalf("events so far: %+v", got)
		}
	}
	paused := slices.ContainsFunc(got, func(e Event) bool { return e.Kind == StatusChanged && e.Status == Paused })
	if got[0].Kind != TrackChanged || got[0].Track.Title != "Song" || got[0].Track.LengthMs != 180000 || !paused {
		t.Fatalf("events %+v", got)
	}
	mu.Lock()
	if !slices.Equal(logged, []string{"now playing: cover: access denied"}) {
		t.Errorf("logged %q", logged)
	}
	mu.Unlock()
	api.mu.Lock()
	if !slices.Equal(api.names[0], []string{"player"}) {
		t.Errorf("read the sessions of %q, want the process name without .exe", api.names[0])
	}
	api.mu.Unlock()
	if _, err := NewSMTC().Watch(context.Background(), target.Target{}); !errors.Is(err, ErrNoPlayer) {
		t.Fatalf("no player: %v", err)
	}
}

// A session that answers with no timeline in the middle of a track is still
// the player's: the track goes on, the player is neither gone nor back, and
// the track is not named again (#933).
func TestSMTCWatchGoesOnThroughASessionWithNoTimeline(t *testing.T) {
	song := func(status string, pos time.Duration) fakeRead {
		return fakeRead{s: &smtcSession{Status: status, Position: pos, Length: 3 * time.Minute, Title: "Song", Artist: "Artist", Album: "Album"}}
	}
	api := &fakeSMTC{reads: []fakeRead{
		song("playing", time.Minute),
		{err: errNoTimeline},
		{err: errNoTimeline},
		song("paused", time.Minute),
		{},
	}}
	useSMTC(t, api)
	m := NewSMTC()
	m.Interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	timeout := time.After(10 * time.Second)
	for done := false; !done; {
		select {
		case e := <-events:
			got = append(got, e)
			done = e.Kind == PlayerGone
		case <-timeout:
			t.Fatalf("events so far: %+v", got)
		}
	}
	tracks := 0
	for _, e := range got {
		if e.Kind == TrackChanged {
			tracks++
		}
	}
	paused := slices.ContainsFunc(got, func(e Event) bool { return e.Kind == StatusChanged && e.Status == Paused })
	if tracks != 1 || !paused || slices.ContainsFunc(got, func(e Event) bool { return e.Kind == PlayerAppeared }) {
		t.Fatalf("events %+v, want the track once, then paused, then the player gone at the end", got)
	}
}

// A session that answers with no playback info in the middle of a track is
// still the player's, as one with no timeline: the track goes on, the player
// is neither gone nor back. That is not a session with no timeline, which
// the bug tracker hears of (#967).
func TestSMTCWatchGoesOnThroughASessionWithNoPlaybackInfo(t *testing.T) {
	song := func(status string) fakeRead {
		return fakeRead{s: &smtcSession{Status: status, Position: time.Minute, Length: 3 * time.Minute, Title: "Song", Artist: "Artist", Album: "Album"}}
	}
	old := noTimelineFor
	noTimelineFor = 0
	t.Cleanup(func() { noTimelineFor = old })
	useSMTC(t, &fakeSMTC{reads: []fakeRead{
		song("playing"),
		{err: errNoPlaybackInfo},
		{err: errNoPlaybackInfo},
		song("paused"),
		{},
	}})
	m := NewSMTC()
	m.Interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	timeout := time.After(10 * time.Second)
	for done := false; !done; {
		select {
		case e := <-events:
			got = append(got, e)
			done = e.Kind == PlayerGone
		case <-timeout:
			t.Fatalf("events so far: %+v", got)
		}
	}
	tracks := 0
	for _, e := range got {
		if e.Kind == TrackChanged {
			tracks++
		}
	}
	paused := slices.ContainsFunc(got, func(e Event) bool { return e.Kind == StatusChanged && e.Status == Paused })
	appeared := slices.ContainsFunc(got, func(e Event) bool { return e.Kind == PlayerAppeared })
	reported := slices.ContainsFunc(got, func(e Event) bool { return e.Kind == NoTimeline })
	if tracks != 1 || !paused || appeared || reported {
		t.Fatalf("events %+v, want the track once, then paused, then the player gone at the end", got)
	}
}

// The first moment of a watch with no timeline is reported once the
// timeline is back, with how long it lasted and what the session said of
// itself; a later one is not. One that goes on is reported while it does
// (#933).
func TestSMTCWatchReportsASessionWithNoTimeline(t *testing.T) {
	song := func(status string) fakeRead {
		return fakeRead{s: &smtcSession{Status: status, Position: time.Minute, Length: 3 * time.Minute, Title: "Song", Artist: "Artist", Album: "Album"}}
	}
	none := fakeRead{s: &smtcSession{Status: "playing", App: "Player.App"}, err: errNoTimeline}
	for _, c := range []struct {
		name  string
		reads []fakeRead
		after time.Duration
		want  map[string]string
	}{
		{"back", []fakeRead{song("playing"), none, none, song("playing"), none, song("paused"), {}}, time.Hour,
			map[string]string{"smtc.reads": "2", "smtc.back": "yes", "smtc.state": "playing", "smtc.app": "Player.App"}},
		{"going on", []fakeRead{song("playing"), none, song("paused"), {}}, 0,
			map[string]string{"smtc.reads": "1", "smtc.back": "no", "smtc.state": "playing", "smtc.app": "Player.App"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			old := noTimelineFor
			noTimelineFor = c.after
			t.Cleanup(func() { noTimelineFor = old })
			useSMTC(t, &fakeSMTC{reads: c.reads})
			m := NewSMTC()
			m.Interval = time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
			if err != nil {
				t.Fatal(err)
			}
			var reports []Event
			timeout := time.After(10 * time.Second)
			for done := false; !done; {
				select {
				case e := <-events:
					if e.Kind == NoTimeline {
						reports = append(reports, e)
					}
					done = e.Kind == PlayerGone
				case <-timeout:
					t.Fatalf("reports so far: %+v", reports)
				}
			}
			if len(reports) != 1 {
				t.Fatalf("reports %+v, want one", reports)
			}
			got := maps.Clone(reports[0].Facts)
			if _, err := strconv.Atoi(got["smtc.gap_ms"]); err != nil {
				t.Errorf("smtc.gap_ms %q", got["smtc.gap_ms"])
			}
			delete(got, "smtc.gap_ms")
			if !maps.Equal(got, c.want) {
				t.Errorf("facts %v, want %v", got, c.want)
			}
		})
	}
}

// Control says what went wrong: no session, or the player refused.
func TestSMTCControlSaysTheAnswer(t *testing.T) {
	api := &fakeSMTC{replies: []error{nil, ErrNoPlayer, errRefused, errors.New("no answer in 10s")}}
	useSMTC(t, api)
	m := NewSMTC()
	m.Target(target.Target{ProcessNames: []string{"player"}})
	for _, want := range []string{"", ErrNoPlayer.Error(), `the player refused "next"`, "no answer"} {
		err := m.Control(proto.CmdNext)
		if (want == "" && err != nil) || (want != "" && (err == nil || !strings.Contains(err.Error(), want))) {
			t.Errorf("want %q: %v", want, err)
		}
	}
	if err := m.Control("rewind"); !errors.Is(err, ErrUnsupported) {
		t.Errorf("rewind: %v", err)
	}
	if err := NewSMTC().Control(proto.CmdNext); !errors.Is(err, ErrNoPlayer) {
		t.Errorf("no player: %v", err)
	}
	if len(api.controls) != 4 {
		t.Errorf("sent %v", api.controls)
	}
}

// A restart Spytify asks of the player through the media session API is a
// restart at the first read back at the start, however short the jump back:
// here from 2 s to 0.8 s, under the 3 s a restart otherwise falls from and
// inside the 2 s slack of a seek (#814). The reads have no report date, and
// the player is gone at the read after, so no other rule sees a restart:
// asked for nothing, the same reads are none.
func TestSMTCSeesTheRestartItAskedForHoweverShort(t *testing.T) {
	read := func(status string, pos time.Duration) fakeRead {
		return fakeRead{s: &smtcSession{Status: status, Position: pos, Length: 3 * time.Minute, Title: "Song", Artist: "Artist", Album: "Album"}}
	}
	for _, asked := range []bool{true, false} {
		t.Run(map[bool]string{true: "asked", false: "not asked"}[asked], func(t *testing.T) {
			api := &fakeSMTC{reads: []fakeRead{read("playing", 2*time.Second)}, replies: []error{nil}}
			useSMTC(t, api)
			m := NewSMTC()
			m.Interval = time.Millisecond
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
			if err != nil {
				t.Fatal(err)
			}
			var got []Event
			timeout := time.After(10 * time.Second)
			// until reads the events up to the one done says.
			until := func(done func(Event) bool) {
				t.Helper()
				for {
					select {
					case e := <-events:
						got = append(got, e)
						if done(e) {
							return
						}
					case <-timeout:
						t.Fatalf("events so far: %+v", got)
					}
				}
			}
			until(func(e Event) bool { return e.Kind == StatusChanged && e.Status == Playing })
			// Where the player should be is known from the second read on:
			// the third has begun once the second is judged.
			for reads := 0; reads < 3; {
				select {
				case <-timeout:
					t.Fatalf("%d reads", reads)
				case <-time.After(time.Millisecond):
				}
				api.mu.Lock()
				reads = len(api.names)
				api.mu.Unlock()
			}
			if asked {
				if err := m.Control(proto.CmdRestart); err != nil {
					t.Fatal(err)
				}
			}
			api.mu.Lock()
			api.reads = []fakeRead{read("playing", 800*time.Millisecond), {}}
			api.mu.Unlock()
			until(func(e Event) bool { return e.Kind == PlayerGone })
			restart := slices.ContainsFunc(got, func(e Event) bool { return e.Kind == TrackChanged && e.Restart })
			if restart != asked {
				t.Fatalf("asked %v: events %+v, restart %v", asked, got, restart)
			}
		})
	}
}

// mixerFeed is the capture helper's side of the mixer: Volumes gives what
// the running helper reports, and each direct read is counted, as each one
// starts the helper once more.
type mixerFeed struct {
	volumes chan float64
	reads   atomic.Int32
}

func (m *mixerFeed) Volume() (float64, error) {
	m.reads.Add(1)
	return 1, nil
}

func (m *mixerFeed) SetVolume(float64) error { return nil }
func (m *mixerFeed) Volumes() <-chan float64 { return m.volumes }

// During a session the watch reports the Volume Mixer slider the capture
// helper reads as it records, when first given and each time it changes. It
// never reads the slider itself: each read would start the helper once more,
// every two seconds of the session (#834).
func TestTheMixerWatchStartsNoHelper(t *testing.T) {
	useSMTC(t, &fakeSMTC{reads: []fakeRead{{}}})
	mixer := &mixerFeed{volumes: make(chan float64)}
	m := NewSMTC()
	m.Interval = time.Millisecond
	m.Mixer = mixer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for _, v := range []float64{1, 1, 0.4, 0.4, 1} {
			select {
			case mixer.volumes <- v:
			case <-ctx.Done():
				return
			}
		}
	}()
	var got []float64
	timeout := time.After(5 * time.Second)
	for len(got) < 3 {
		select {
		case e := <-events:
			if e.Kind == VolumeChanged {
				got = append(got, e.Volume)
			}
		case <-timeout:
			t.Fatalf("volumes %v, want three; the watch read the slider %d times", got, mixer.reads.Load())
		}
	}
	if want := []float64{1, 0.4, 1}; !slices.Equal(got, want) {
		t.Fatalf("volumes %v, want %v", got, want)
	}
	if n := mixer.reads.Load(); n != 0 {
		t.Fatalf("the watch read the slider %d times, starting the helper as often", n)
	}
}

// The checks ask the API whether it answers.
func TestSMTCAnswersSaysTheAPIsAnswer(t *testing.T) {
	api := &fakeSMTC{}
	useSMTC(t, api)
	if err := SMTCAnswers(); err != nil {
		t.Fatalf("answering API: %v", err)
	}
	api.answer = errors.New("Class not registered")
	if err := SMTCAnswers(); err == nil || err.Error() != "Class not registered" {
		t.Fatalf("silent API: %v", err)
	}
}

// A call is looked at after 1, 2, 4, 8 then every 16 ms: one that ends in
// 10 ms is looked at 5 times, where every millisecond made it 11.
func TestACallIsLookedAtLessAndLessOften(t *testing.T) {
	var waits []time.Duration
	looks, waited := 1, time.Duration(0)
	for w := awaitFirst; waited < 10*time.Millisecond; w = nextAwait(w) {
		waits = append(waits, w)
		waited += w
		looks++
	}
	if want := []time.Duration{1, 2, 4, 8}; !slices.Equal(waits, scale(want, time.Millisecond)) || looks != 5 {
		t.Fatalf("waits %v, %d looks", waits, looks)
	}
	if got := nextAwait(awaitLast); got != awaitLast {
		t.Fatalf("after %v the wait is %v", awaitLast, got)
	}
}

func scale(ds []time.Duration, unit time.Duration) []time.Duration {
	out := make([]time.Duration, len(ds))
	for i, d := range ds {
		out[i] = d * unit
	}
	return out
}

// The media session backend starts no process: Spytify read what plays on
// Windows, and sent the player its commands, through a hidden PowerShell,
// which security software took for malware and quarantined with Spytify
// (#816). The backend's files, for every OS, import neither os/exec nor
// the proc package, call nothing that starts a program, and name no
// PowerShell. The parser reads them whatever this test runs on.
func TestTheMediaSessionBackendStartsNoProcess(t *testing.T) {
	files, err := filepath.Glob("smtc*.go")
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	read := 0
	for _, name := range files {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		read++
		for _, imp := range f.Imports {
			switch p, _ := strconv.Unquote(imp.Path.Value); p {
			case "os/exec", "github.com/spytify/spytify/internal/proc":
				t.Errorf("%s: imports %s", fset.Position(imp.Pos()), p)
			}
		}
		ast.Inspect(f, func(n ast.Node) bool {
			switch n := n.(type) {
			case *ast.SelectorExpr:
				switch n.Sel.Name {
				case "StartProcess", "ForkExec", "CreateProcess", "CreateProcessAsUser", "ShellExecute", "ShellExecuteEx", "WinExec":
					t.Errorf("%s: calls %s", fset.Position(n.Pos()), n.Sel.Name)
				}
			case *ast.BasicLit:
				if n.Kind == token.STRING && strings.Contains(strings.ToLower(n.Value), "powershell") {
					t.Errorf("%s: names PowerShell: %s", fset.Position(n.Pos()), n.Value)
				}
			}
			return true
		})
	}
	// smtc.go, smtc_windows.go and smtc_other.go.
	if read < 3 {
		t.Fatalf("read %d of the backend's files in %q", read, files)
	}
}

// The player's volume, read or set, is its Volume Mixer slider (#755): the
// media session API has none. Without a mixer there is none to read or
// set.
func TestThePlayersVolumeIsItsMixerSlider(t *testing.T) {
	m := NewSMTC()
	if _, err := m.Volume(); !errors.Is(err, ErrUnsupported) {
		t.Errorf("volume with no mixer: %v, want ErrUnsupported", err)
	}
	if err := m.SetVolume(1); !errors.Is(err, ErrUnsupported) {
		t.Errorf("set volume with no mixer: %v, want ErrUnsupported", err)
	}
	mixer := &mixerSlider{at: 0.25}
	m.Mixer = mixer
	if v, err := m.Volume(); v != 0.25 || err != nil {
		t.Errorf("volume %v, %v, want the slider's 0.25", v, err)
	}
	if err := m.SetVolume(1); err != nil || !slices.Equal(mixer.set, []float64{1}) {
		t.Errorf("set volume 1: %v, the slider was set to %v", err, mixer.set)
	}
}

// mixerSlider is a Volume Mixer slider at a volume, which lists what it
// is set to.
type mixerSlider struct {
	at  float64
	set []float64
}

func (m *mixerSlider) Volume() (float64, error)  { return m.at, nil }
func (m *mixerSlider) SetVolume(v float64) error { m.set = append(m.set, v); return nil }
func (m *mixerSlider) Volumes() <-chan float64   { return nil }
