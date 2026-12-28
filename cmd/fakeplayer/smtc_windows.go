package main

import (
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	winrt "github.com/saltosystems/winrt-go"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
)

// The media session is published as an app that plays its own audio
// publishes one: through a Windows.Media.Playback.MediaPlayer whose command
// manager is off, so that the app, not the MediaPlayer, says what plays and
// answers the buttons. Its app id is the executable's name, fakeplayer.exe,
// which no real player's name is part of.
//
// The calls go through each interface's table of methods, in the order of
// the Windows SDK's headers (windows.media.h, windows.media.playback.h):
// the six methods of IInspectable come first. A TimeSpan is an int64 in
// 100 ns units, one argument slot on 64-bit Windows.
const (
	iidMediaPlayer2           = "3c841218-2123-4fc5-9082-2f883f77bdf5"
	iidMediaPlayer3           = "ee0660da-031b-4feb-bd9b-92e0a0a8d299"
	iidSMTC                   = "99fa3ff4-1742-42a6-902e-087d41f965ec"
	iidSMTC2                  = "ea98d2f6-7f3c-4af2-a586-72889808efb1"
	iidMusicProperties2       = "00368462-97d3-44b9-b00f-008afcefaf18"
	iidTimelineProperties     = "5125316a-c3a2-475b-8507-93534dc88f15"
	iidButtonPressedArgs      = "b7f47116-a56f-4dc8-9e11-92031f4a87c2"
	iidPositionRequestArgs    = "b4493f88-eb28-4961-9c14-335e44f3e125"
	iidStreamReferenceStatics = "857309dc-3fbf-4e7d-986f-ef3b1a07a964"
	iidRandomAccessStream     = "905a0fe1-bc53-11df-8c49-001e4fc686da"

	classSMTC                 = "Windows.Media.SystemMediaTransportControls"
	classButtonPressedArgs    = "Windows.Media.SystemMediaTransportControlsButtonPressedEventArgs"
	classPositionRequestArgs  = "Windows.Media.PlaybackPositionChangeRequestedEventArgs"
	classTimelineProperties   = "Windows.Media.SystemMediaTransportControlsTimelineProperties"
	classMediaPlayer          = "Windows.Media.Playback.MediaPlayer"
	classStreamReference      = "Windows.Storage.Streams.RandomAccessStreamReference"
	slotMediaPlayer2SMTC      = 6  // IMediaPlayer2.get_SystemMediaTransportControls
	slotMediaPlayer3Commands  = 17 // IMediaPlayer3.get_CommandManager
	slotCommandsIsEnabled     = 7  // IMediaPlaybackCommandManager.put_IsEnabled
	slotSMTCPlaybackStatus    = 7
	slotSMTCDisplayUpdater    = 8
	slotSMTCIsEnabled         = 11
	slotSMTCIsPlayEnabled     = 13
	slotSMTCIsPauseEnabled    = 17
	slotSMTCIsPreviousEnabled = 25
	slotSMTCIsNextEnabled     = 27
	slotSMTCAddButtons        = 32
	slotSMTCRemoveButtons     = 33
	slotSMTC2UpdateTimeline   = 12
	slotSMTC2AddSeeks         = 13
	slotSMTC2RemoveSeeks      = 14
	slotDisplayType           = 7
	slotDisplayThumbnail      = 11
	slotDisplayMusic          = 12
	slotDisplayClearAll       = 16
	slotDisplayUpdate         = 17
	slotMusicTitle            = 7
	slotMusicAlbumArtist      = 9
	slotMusicArtist           = 11
	slotMusic2AlbumTitle      = 7
	slotMusic2TrackNumber     = 9
	slotTimelineStart         = 7
	slotTimelineEnd           = 9
	slotTimelineMinSeek       = 11
	slotTimelineMaxSeek       = 13
	slotTimelinePosition      = 15
	slotButtonArgsButton      = 6
	slotPositionArgsPosition  = 6
	slotStreamRefFromStream   = 8 // IRandomAccessStreamReferenceStatics.CreateFromStream

	mediaTypeMusic = 1 // MediaPlaybackType.Music
	// MediaPlaybackStatus.
	statusStopped = 2
	statusPlaying = 3
	statusPaused  = 4
)

// The buttons of SystemMediaTransportControlsButton the player answers,
// and the player's command for each.
var buttonCommands = map[int32]string{0: "play", 1: "pause", 2: "pause", 6: "next", 7: "previous"}

var procCreateStreamOnFile = windows.NewLazySystemDLL("shcore.dll").NewProc("CreateRandomAccessStreamOnFile")

// mediaSession is the player's media session. Its calls run on a thread of
// its own, in the multithreaded apartment, as the recorder's reader does;
// the buttons arrive on Windows' threads and go to the player in order. A
// goroutine of its own drives the reporter, which tells when the session
// hears of each change.
type mediaSession struct {
	calls   chan func()
	cmds    chan string
	stopped chan struct{}
	// in carries what the reporter is to take, to the goroutine that
	// drives it; driven is closed once that goroutine is done.
	in       chan func(time.Time)
	driven   chan struct{}
	mu       sync.RWMutex // read by the senders, written by close
	inClosed bool

	b   fake.Behavior
	rep *fake.Reporter

	player, smtc, smtc2, display, timeline *ole.IUnknown
	buttons, seeks                         *foundation.TypedEventHandler
	buttonsToken, seeksToken               foundation.EventRegistrationToken
}

// openSession publishes the media session, stopped with nothing to play,
// at once or b.SessionLagMs later, and hands the buttons pressed to
// control.
func openSession(b fake.Behavior, control func(string) error) (*mediaSession, error) {
	start := time.Now()
	s := &mediaSession{
		calls: make(chan func()), cmds: make(chan string, 64), stopped: make(chan struct{}),
		in: make(chan func(time.Time), 256), driven: make(chan struct{}),
		b: b, rep: fake.NewReporter(b, start),
	}
	started := make(chan error)
	go s.run(started)
	if err := <-started; err != nil {
		return nil, err
	}
	late := b.SessionLagMs > 0
	if !late {
		if err := s.do(s.open); err != nil {
			s.do(s.release)
			close(s.calls)
			return nil, err
		}
	}
	go s.drive(!late, start.Add(ms(b.SessionLagMs)))
	go func() {
		for {
			select {
			case cmd := <-s.cmds:
				fmt.Printf("%s fakeplayer: %s from the media session\n", time.Now().Format("15:04:05.000"), cmd)
				if err := control(cmd); err != nil {
					fmt.Printf("fakeplayer: %s: %v\n", cmd, err)
				}
			case <-s.stopped:
				return
			}
		}
	}()
	return s, nil
}

func (s *mediaSession) run(started chan<- error) {
	runtime.LockOSThread()
	// RO_INIT_MULTITHREADED; S_FALSE says the thread already was.
	if err := ole.RoInitialize(1); err != nil {
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			started <- fmt.Errorf("the Windows Runtime: %w", err)
			return
		}
	}
	started <- nil
	for f := range s.calls {
		f()
	}
}

// do runs f on the session's thread.
func (s *mediaSession) do(f func() error) error {
	done := make(chan error, 1)
	s.calls <- func() { done <- f() }
	return <-done
}

func (s *mediaSession) open() error {
	insp, err := ole.RoActivateInstance(classMediaPlayer)
	if err != nil {
		return fmt.Errorf("MediaPlayer: %w", err)
	}
	s.player = &insp.IUnknown
	mp3, err := s.player.QueryInterface(ole.NewGUID(iidMediaPlayer3))
	if err != nil {
		return fmt.Errorf("MediaPlayer: %w", err)
	}
	defer mp3.Release()
	commands, err := callObject(asUnknown(mp3), slotMediaPlayer3Commands)
	if err != nil {
		return fmt.Errorf("MediaPlayer's command manager: %w", err)
	}
	defer commands.Release()
	if err := call(commands, slotCommandsIsEnabled, 0); err != nil {
		return fmt.Errorf("turning the command manager off: %w", err)
	}
	mp2, err := s.player.QueryInterface(ole.NewGUID(iidMediaPlayer2))
	if err != nil {
		return fmt.Errorf("MediaPlayer: %w", err)
	}
	defer mp2.Release()
	if s.smtc, err = callObject(asUnknown(mp2), slotMediaPlayer2SMTC); err != nil {
		return fmt.Errorf("the media controls: %w", err)
	}
	smtc2, err := s.smtc.QueryInterface(ole.NewGUID(iidSMTC2))
	if err != nil {
		return fmt.Errorf("the media controls: %w", err)
	}
	s.smtc2 = asUnknown(smtc2)
	if s.display, err = callObject(s.smtc, slotSMTCDisplayUpdater); err != nil {
		return fmt.Errorf("the media controls' display: %w", err)
	}
	tl, err := ole.RoActivateInstance(classTimelineProperties)
	if err != nil {
		return fmt.Errorf("timeline: %w", err)
	}
	defer tl.Release()
	timeline, err := tl.QueryInterface(ole.NewGUID(iidTimelineProperties))
	if err != nil {
		return fmt.Errorf("timeline: %w", err)
	}
	s.timeline = asUnknown(timeline)

	s.buttons = foundation.NewTypedEventHandler(handlerIID(classButtonPressedArgs, iidButtonPressedArgs), func(_ *foundation.TypedEventHandler, _, args unsafe.Pointer) {
		var b int32
		if err := call((*ole.IUnknown)(args), slotButtonArgsButton, uintptr(unsafe.Pointer(&b))); err != nil {
			fmt.Printf("fakeplayer: a button: %v\n", err)
			return
		}
		if cmd, ok := buttonCommands[b]; ok {
			s.command(cmd)
		}
	})
	if err := call(s.smtc, slotSMTCAddButtons, uintptr(unsafe.Pointer(s.buttons)), uintptr(unsafe.Pointer(&s.buttonsToken))); err != nil {
		return fmt.Errorf("the media controls' buttons: %w", err)
	}
	s.seeks = foundation.NewTypedEventHandler(handlerIID(classPositionRequestArgs, iidPositionRequestArgs), func(_ *foundation.TypedEventHandler, _, args unsafe.Pointer) {
		var pos int64
		if err := call((*ole.IUnknown)(args), slotPositionArgsPosition, uintptr(unsafe.Pointer(&pos))); err != nil {
			fmt.Printf("fakeplayer: a seek: %v\n", err)
			return
		}
		// The fake player only starts an item again; the recorder asks
		// nothing else.
		if pos != 0 {
			fmt.Printf("%s fakeplayer: a seek to %d ms, which it cannot do\n", time.Now().Format("15:04:05.000"), pos/10000)
			return
		}
		switch s.b.Restart {
		case fake.RestartEcho:
			fmt.Printf("%s fakeplayer: a seek to 0, told and not made\n", time.Now().Format("15:04:05.000"))
			s.send(func(now time.Time) { s.rep.Echo(now) }, false)
		case fake.RestartRefuse:
			fmt.Printf("%s fakeplayer: a seek to 0, refused\n", time.Now().Format("15:04:05.000"))
		default:
			s.command("restart")
		}
	})
	if err := call(s.smtc2, slotSMTC2AddSeeks, uintptr(unsafe.Pointer(s.seeks)), uintptr(unsafe.Pointer(&s.seeksToken))); err != nil {
		return fmt.Errorf("the media controls' seeks: %w", err)
	}
	for _, slot := range []int{slotSMTCIsPlayEnabled, slotSMTCIsPauseEnabled, slotSMTCIsPreviousEnabled, slotSMTCIsNextEnabled, slotSMTCIsEnabled} {
		if err := call(s.smtc, slot, 1); err != nil {
			return fmt.Errorf("turning the media controls on: %w", err)
		}
	}
	if err := s.setDisplay(meta.TrackInfo{}); err != nil {
		return err
	}
	if err := s.setTimeline(0, 0); err != nil {
		return err
	}
	return s.setStatus(meta.Stopped)
}

// handlerIID is the IID of TypedEventHandler<SystemMediaTransportControls,
// args>, the delegate an event of the media controls takes.
func handlerIID(argsClass, argsIID string) *ole.GUID {
	return ole.NewGUID(winrt.ParameterizedInstanceGUID(foundation.GUIDTypedEventHandler,
		fmt.Sprintf("rc(%s;{%s})", classSMTC, iidSMTC),
		fmt.Sprintf("rc(%s;{%s})", argsClass, argsIID)))
}

// command hands a button to the player, unless the session is closed. It
// never waits: Windows waits for the handler to return.
func (s *mediaSession) command(cmd string) {
	select {
	case <-s.stopped:
		return
	default:
	}
	select {
	case s.cmds <- cmd:
	default:
		fmt.Printf("fakeplayer: %s dropped: too many commands at once\n", cmd)
	}
}

// update hands the reporter what the player made heard now.
func (s *mediaSession) update(ev meta.Event) {
	s.send(func(now time.Time) { s.rep.Heard(ev, now) }, true)
}

// playAgain tells the session the player plays, after it said paused while
// the player played on for ran: its position is where the player is, when
// the track did not change meanwhile.
func (s *mediaSession) playAgain(ran time.Duration) {
	s.send(func(now time.Time) {
		pos := s.rep.PositionMs(now) + ran.Milliseconds()
		s.rep.Heard(meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: pos}, now)
	}, true)
}

// send hands f to the goroutine that drives the reporter, unless the
// session is closed. From one of Windows' threads, it never waits.
func (s *mediaSession) send(f func(time.Time), wait bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.inClosed {
		return
	}
	if wait {
		s.in <- f
		return
	}
	select {
	case s.in <- f:
	default:
		fmt.Println("fakeplayer: media session: a report dropped: too many at once")
	}
}

// drive takes what the player makes heard and publishes the reports when
// they are due. A session not open yet opens at openAt, with what plays
// then; until then, the reporter follows the player and nothing is told.
func (s *mediaSession) drive(open bool, openAt time.Time) {
	defer close(s.driven)
	timer := time.NewTimer(time.Hour)
	defer timer.Stop()
	for {
		wake := s.rep.Next()
		if !open && !openAt.IsZero() && (wake.IsZero() || openAt.Before(wake)) {
			wake = openAt
		}
		var tick <-chan time.Time
		if !wake.IsZero() {
			timer.Reset(time.Until(wake))
			tick = timer.C
		}
		done := false
		select {
		case f, ok := <-s.in:
			if ok {
				f(time.Now())
			} else {
				done = true
			}
		case <-tick:
		}
		now := time.Now()
		if !open && !openAt.IsZero() && !now.Before(openAt) {
			openAt = time.Time{}
			if err := s.do(s.open); err != nil {
				fmt.Printf("fakeplayer: media session: %v\n", err)
				s.do(s.release)
			} else {
				open = true
				// Opening takes time, and Windows dates the timeline when
				// it is told: it is told where the player is now.
				now = time.Now()
				fmt.Printf("%s fakeplayer: the media session is published\n", now.Format("15:04:05.000"))
				s.publishAll(s.rep.Snapshot(now))
			}
		}
		if reports := s.rep.Take(now); open {
			s.publishAll(reports)
		}
		if done {
			return
		}
	}
}

// publishAll tells the session reports, and prints each.
func (s *mediaSession) publishAll(reports []fake.SessionReport) {
	if len(reports) == 0 {
		return
	}
	err := s.do(func() error {
		for _, r := range reports {
			if err := s.publish(r); err != nil {
				return err
			}
		}
		return nil
	})
	at := time.Now().Format("15:04:05.000")
	for _, r := range reports {
		switch r.Kind {
		case fake.ReportDisplay:
			fmt.Printf("%s   session: %q\n", at, r.Track.Title)
		case fake.ReportTimeline:
			fmt.Printf("%s   session: at %d of %d ms\n", at, r.PositionMs, r.LengthMs)
		case fake.ReportStatus:
			fmt.Printf("%s   session: %s\n", at, r.Status)
		}
	}
	if err != nil {
		fmt.Printf("fakeplayer: media session: %v\n", err)
	}
}

func (s *mediaSession) publish(r fake.SessionReport) error {
	if s.smtc == nil {
		return nil
	}
	switch r.Kind {
	case fake.ReportDisplay:
		return s.setDisplay(r.Track)
	case fake.ReportTimeline:
		return s.setTimeline(r.PositionMs, r.LengthMs)
	case fake.ReportStatus:
		return s.setStatus(r.Status)
	}
	return nil
}

func (s *mediaSession) setStatus(st meta.Status) error {
	v := statusStopped
	switch st {
	case meta.Playing:
		v = statusPlaying
	case meta.Paused:
		v = statusPaused
	}
	if err := call(s.smtc, slotSMTCPlaybackStatus, uintptr(v)); err != nil {
		return fmt.Errorf("status: %w", err)
	}
	return nil
}

func (s *mediaSession) setTimeline(posMs, lengthMs int64) error {
	length, pos := uintptr(lengthMs*10000), uintptr(posMs*10000)
	for _, c := range []struct {
		slot int
		v    uintptr
	}{{slotTimelineStart, 0}, {slotTimelineEnd, length}, {slotTimelineMinSeek, 0}, {slotTimelineMaxSeek, length}, {slotTimelinePosition, pos}} {
		if err := call(s.timeline, c.slot, c.v); err != nil {
			return fmt.Errorf("timeline: %w", err)
		}
	}
	if err := call(s.smtc2, slotSMTC2UpdateTimeline, uintptr(unsafe.Pointer(s.timeline))); err != nil {
		return fmt.Errorf("timeline: %w", err)
	}
	return nil
}

// setDisplay says what plays: nothing for an empty track. A cover that
// cannot be read is left out.
func (s *mediaSession) setDisplay(t meta.TrackInfo) error {
	if err := call(s.display, slotDisplayClearAll); err != nil {
		return fmt.Errorf("display: %w", err)
	}
	if !t.Empty() {
		if err := s.setMusic(t); err != nil {
			return fmt.Errorf("display: %w", err)
		}
		if t.ArtURL != "" {
			if err := s.setCover(t.ArtURL); err != nil {
				fmt.Printf("fakeplayer: cover %s: %v\n", t.ArtURL, err)
			}
		}
	}
	if err := call(s.display, slotDisplayUpdate); err != nil {
		return fmt.Errorf("display: %w", err)
	}
	return nil
}

func (s *mediaSession) setMusic(t meta.TrackInfo) error {
	if err := call(s.display, slotDisplayType, mediaTypeMusic); err != nil {
		return err
	}
	music, err := callObject(s.display, slotDisplayMusic)
	if err != nil {
		return err
	}
	defer music.Release()
	m2, err := music.QueryInterface(ole.NewGUID(iidMusicProperties2))
	if err != nil {
		return err
	}
	defer m2.Release()
	album := asUnknown(m2)
	for _, c := range []struct {
		obj  *ole.IUnknown
		slot int
		v    string
	}{
		{music, slotMusicTitle, t.Title},
		{music, slotMusicArtist, strings.Join(t.Artists, ", ")},
		{music, slotMusicAlbumArtist, strings.Join(t.AlbumArtists, ", ")},
		{album, slotMusic2AlbumTitle, t.Album},
	} {
		if err := putString(c.obj, c.slot, c.v); err != nil {
			return err
		}
	}
	return call(album, slotMusic2TrackNumber, uintptr(max(t.TrackNumber, 0)))
}

func putString(obj *ole.IUnknown, slot int, v string) error {
	h, err := ole.NewHString(v)
	if err != nil {
		return err
	}
	defer ole.DeleteHString(h)
	return call(obj, slot, uintptr(h))
}

// setCover gives the display the cover file at u, a file URL.
func (s *mediaSession) setCover(u string) error {
	path, err := filePath(u)
	if err != nil {
		return err
	}
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	var stream *ole.IUnknown
	if hr, _, _ := procCreateStreamOnFile.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(ole.NewGUID(iidRandomAccessStream))), uintptr(unsafe.Pointer(&stream))); hr != 0 {
		return ole.NewError(hr)
	}
	defer stream.Release()
	statics, err := ole.RoGetActivationFactory(classStreamReference, ole.NewGUID(iidStreamReferenceStatics))
	if err != nil {
		return err
	}
	defer statics.Release()
	ref, err := callObject(asUnknown(statics), slotStreamRefFromStream, uintptr(unsafe.Pointer(stream)))
	if err != nil {
		return err
	}
	defer ref.Release()
	return call(s.display, slotDisplayThumbnail, uintptr(unsafe.Pointer(ref)))
}

// filePath is the path of a file URL, as the fake player makes them.
func filePath(u string) (string, error) {
	pu, err := url.Parse(u)
	if err != nil {
		return "", err
	}
	if pu.Scheme != "file" {
		return "", fmt.Errorf("not a file")
	}
	// file:///C:/dir/cover.jpg
	return filepath.FromSlash(strings.TrimPrefix(pu.Path, "/")), nil
}

// close takes the session away: a recorder then sees no media session.
// What is due by then is told first; what would come later is not.
func (s *mediaSession) close() {
	close(s.stopped)
	s.mu.Lock()
	s.inClosed = true
	close(s.in)
	s.mu.Unlock()
	<-s.driven
	s.do(func() error {
		if s.smtc != nil {
			_ = call(s.smtc, slotSMTCIsEnabled, 0)
		}
		return s.release()
	})
	close(s.calls)
}

func (s *mediaSession) release() error {
	if s.smtc != nil && s.buttonsToken.Value != 0 {
		_ = call(s.smtc, slotSMTCRemoveButtons, uintptr(s.buttonsToken.Value))
	}
	if s.smtc2 != nil && s.seeksToken.Value != 0 {
		_ = call(s.smtc2, slotSMTC2RemoveSeeks, uintptr(s.seeksToken.Value))
	}
	for _, h := range []*foundation.TypedEventHandler{s.buttons, s.seeks} {
		if h != nil {
			h.Release()
		}
	}
	for _, o := range []*ole.IUnknown{s.timeline, s.display, s.smtc2, s.smtc, s.player} {
		if o != nil {
			o.Release()
		}
	}
	s.buttons, s.seeks, s.timeline, s.display, s.smtc2, s.smtc, s.player = nil, nil, nil, nil, nil, nil, nil
	return nil
}

// asUnknown is the IUnknown of any COM interface.
func asUnknown[T any](p *T) *ole.IUnknown { return (*ole.IUnknown)(unsafe.Pointer(p)) }
