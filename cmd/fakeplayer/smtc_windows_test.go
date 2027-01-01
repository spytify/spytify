package main

import (
	"bytes"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"github.com/saltosystems/winrt-go/windows/media/control"
	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
)

// The session is read as the recorder reads it, through Windows' session
// manager, and its buttons are pressed the way the recorder presses them.
// CI's Windows runners list no media sessions, so this runs on a desktop
// only.
func TestTheMediaSessionSaysWhatPlaysAndObeysTheButtons(t *testing.T) {
	if os.Getenv("SPYTIFY_FAKE_SESSION") == "" {
		t.Skip("publishes a media session, which the keyboard's media keys may reach while it lasts: set SPYTIFY_FAKE_SESSION=1")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.RoInitialize(1); err != nil {
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			t.Fatal(err)
		}
	}
	cmds := make(chan string, 16)
	// The player follows play and pause at once, as a player does: Windows
	// hands no Pause to a session that says it is paused.
	var published atomic.Pointer[mediaSession]
	s, err := openSession(fake.Behavior{}, func(c string) error {
		cmds <- c
		if st := map[string]meta.Status{"play": meta.Playing, "pause": meta.Paused}[c]; st != "" {
			published.Load().update(meta.Event{Kind: meta.StatusChanged, Status: st, PositionMs: -1})
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	published.Store(s)
	closed := false
	defer func() {
		if !closed {
			s.close()
		}
	}()
	cover, err := filepath.Abs(filepath.Join("..", "..", "testdata", "covers", "cover-01.jpg"))
	if err != nil {
		t.Fatal(err)
	}
	track := meta.TrackInfo{
		Title: "Fake Song", Artists: []string{"Fake Artist", "Guest"}, Album: "Fake Album", AlbumArtists: []string{"Fake Band"},
		TrackNumber: 7, LengthMs: 61000, ArtURL: (&url.URL{Scheme: "file", Path: "/" + filepath.ToSlash(cover)}).String(),
	}
	s.update(meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: -1})
	s.update(meta.Event{Kind: meta.TrackChanged, Track: track, PositionMs: 0})
	heard := time.Now()

	m := sessionManager(t)
	defer m.Release()
	sess := waitForSession(t, m, true)
	defer sess.Release()
	// The session manager hears of a change a moment after it is made.
	waitForStatus(t, sess, control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPlaying)

	props := mediaProperties(t, sess)
	for _, c := range [][2]string{
		{props.title, "Fake Song"}, {props.artist, "Fake Artist, Guest"}, {props.album, "Fake Album"}, {props.albumArtist, "Fake Band"},
	} {
		if c[0] != c[1] {
			t.Errorf("read %q, want %q", c[0], c[1])
		}
	}
	if props.trackNumber != 7 {
		t.Errorf("track number %d, want 7", props.trackNumber)
	}
	want, err := os.ReadFile(cover)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(props.thumbnail, want) {
		t.Errorf("the thumbnail is %d bytes, not the cover's %d", len(props.thumbnail), len(want))
	}
	pos, length, updated := readTimeline(t, sess)
	if length != 61000*time.Millisecond || pos != 0 {
		t.Errorf("timeline: at %v of %v, want 0 of 61s", pos, length)
	}
	// Windows dates the report when it is published.
	if d := updated.Sub(heard); d < -time.Second || d > time.Second {
		t.Errorf("timeline dated %v, published at %v", updated, heard)
	}

	time.Sleep(300 * time.Millisecond)
	s.update(meta.Event{Kind: meta.StatusChanged, Status: meta.Paused, PositionMs: -1})
	waitForStatus(t, sess, control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPaused)
	if pos, _, _ := readTimeline(t, sess); pos < 300*time.Millisecond || pos > time.Second {
		t.Errorf("paused at %v, want where it was, about 300 ms in", pos)
	}

	press(t, "play", sess.TryPlayAsync)
	expect(t, cmds, "play")
	waitForStatus(t, sess, control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPlaying)
	// Windows answers a play that the status says is done, and tells the
	// player nothing: a player that tells its status late misses it.
	press(t, "play again", sess.TryPlayAsync)
	expect(t, cmds, "")
	press(t, "pause", sess.TryPauseAsync)
	expect(t, cmds, "pause")
	waitForStatus(t, sess, control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPaused)
	press(t, "next", sess.TrySkipNextAsync)
	expect(t, cmds, "next")
	press(t, "previous", sess.TrySkipPreviousAsync)
	expect(t, cmds, "previous")
	press(t, "restart", func() (*foundation.IAsyncOperation, error) { return sess.TryChangePlaybackPositionAsync(0) })
	expect(t, cmds, "restart")
	// Not one the player follows: it is said, and nothing more.
	press(t, "a seek to 5 s", func() (*foundation.IAsyncOperation, error) { return sess.TryChangePlaybackPositionAsync(5000 * 10000) })
	expect(t, cmds, "")

	s.close()
	closed = true
	waitForSession(t, m, false)
}

// press presses a button of the session, which Windows says it handed on.
func press(t *testing.T, name string, op func() (*foundation.IAsyncOperation, error)) {
	t.Helper()
	o, err := op()
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if ok, err := awaitBool(o); err != nil || !ok {
		t.Fatalf("%s: answered %v, %v", name, ok, err)
	}
}

// expect waits for the player to be told cmd, and nothing else; "" is
// nothing at all.
func expect(t *testing.T, cmds <-chan string, cmd string) {
	t.Helper()
	wait := 5 * time.Second
	if cmd == "" {
		wait = 300 * time.Millisecond
	}
	select {
	case c := <-cmds:
		if c != cmd {
			t.Fatalf("the player was told %q, want %q", c, cmd)
		}
	case <-time.After(wait):
		if cmd != "" {
			t.Fatalf("the player was not told %q", cmd)
		}
	}
}

func waitForStatus(t *testing.T, sess *control.GlobalSystemMediaTransportControlsSession, want control.GlobalSystemMediaTransportControlsSessionPlaybackStatus) {
	t.Helper()
	var st control.GlobalSystemMediaTransportControlsSessionPlaybackStatus
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if st = playbackStatus(t, sess); st == want {
			return
		}
	}
	t.Fatalf("status %d, want %d", st, want)
}

func sessionManager(t *testing.T) *control.GlobalSystemMediaTransportControlsSessionManager {
	t.Helper()
	op, err := control.GlobalSystemMediaTransportControlsSessionManagerRequestAsync()
	if err != nil {
		t.Fatal(err)
	}
	p, err := await(op)
	if err != nil {
		t.Fatal(err)
	}
	return (*control.GlobalSystemMediaTransportControlsSessionManager)(p)
}

// waitForSession waits for this process's session to be there, or gone.
// There, it is given; gone, nil is.
func waitForSession(t *testing.T, m *control.GlobalSystemMediaTransportControlsSessionManager, there bool) *control.GlobalSystemMediaTransportControlsSession {
	t.Helper()
	exe := strings.ToLower(filepath.Base(os.Args[0]))
	var ids []string
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		list, err := m.GetSessions()
		if err != nil {
			t.Fatal(err)
		}
		n, err := list.GetSize()
		if err != nil {
			t.Fatal(err)
		}
		ids = ids[:0]
		var found *control.GlobalSystemMediaTransportControlsSession
		for i := range n {
			p, err := list.GetAt(i)
			if err != nil {
				t.Fatal(err)
			}
			sess := (*control.GlobalSystemMediaTransportControlsSession)(p)
			id, _ := sess.GetSourceAppUserModelId()
			ids = append(ids, id)
			if found == nil && strings.ToLower(id) == exe {
				found = sess
				continue
			}
			sess.Release()
		}
		list.Release()
		if found != nil && there {
			return found
		}
		if found != nil {
			found.Release()
		} else if !there {
			return nil
		}
	}
	if there {
		t.Fatalf("no media session of %s; the sessions are %q", exe, ids)
	}
	t.Fatalf("the media session of %s is still there", exe)
	return nil
}

type readProperties struct {
	title, artist, album, albumArtist string
	trackNumber                       int32
	thumbnail                         []byte
}

func mediaProperties(t *testing.T, sess *control.GlobalSystemMediaTransportControlsSession) readProperties {
	t.Helper()
	op, err := sess.TryGetMediaPropertiesAsync()
	if err != nil {
		t.Fatal(err)
	}
	p, err := await(op)
	if err != nil {
		t.Fatal(err)
	}
	props := (*control.GlobalSystemMediaTransportControlsSessionMediaProperties)(p)
	defer props.Release()
	var r readProperties
	for _, f := range []struct {
		get func() (string, error)
		to  *string
	}{{props.GetTitle, &r.title}, {props.GetArtist, &r.artist}, {props.GetAlbumTitle, &r.album}, {props.GetAlbumArtist, &r.albumArtist}} {
		if *f.to, err = f.get(); err != nil {
			t.Fatal(err)
		}
	}
	if r.trackNumber, err = props.GetTrackNumber(); err != nil {
		t.Fatal(err)
	}
	ref, err := props.GetThumbnail()
	if err != nil || ref == nil {
		t.Fatalf("no thumbnail: %v", err)
	}
	defer ref.Release()
	sop, err := ref.OpenReadAsync()
	if err != nil {
		t.Fatal(err)
	}
	stream, err := await(sop)
	if err != nil {
		t.Fatal(err)
	}
	defer (*ole.IUnknown)(stream).Release()
	if r.thumbnail, err = readStream((*ole.IUnknown)(stream)); err != nil {
		t.Fatal(err)
	}
	return r
}

func playbackStatus(t *testing.T, sess *control.GlobalSystemMediaTransportControlsSession) control.GlobalSystemMediaTransportControlsSessionPlaybackStatus {
	t.Helper()
	info, err := sess.GetPlaybackInfo()
	if err != nil || info == nil {
		t.Fatalf("no playback info: %v", err)
	}
	defer info.Release()
	st, err := info.GetPlaybackStatus()
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func readTimeline(t *testing.T, sess *control.GlobalSystemMediaTransportControlsSession) (pos, length time.Duration, updated time.Time) {
	t.Helper()
	tl, err := sess.GetTimelineProperties()
	if err != nil || tl == nil {
		t.Fatalf("no timeline: %v", err)
	}
	defer tl.Release()
	p, err := tl.GetPosition()
	if err != nil {
		t.Fatal(err)
	}
	start, _ := tl.GetStartTime()
	end, _ := tl.GetEndTime()
	u, _ := tl.GetLastUpdatedTime()
	// A date is in 100 ns units since 1601.
	return time.Duration(p.Duration) * 100, time.Duration(end.Duration-start.Duration) * 100, time.Unix(0, (u.UniversalTime-116444736000000000)*100)
}

func waitFor(op *foundation.IAsyncOperation) error {
	info := (*foundation.IAsyncInfo)(unsafe.Pointer(op.MustQueryInterface(ole.NewGUID(foundation.GUIDIAsyncInfo))))
	defer info.Release()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		st, err := info.GetStatus()
		if err != nil {
			return err
		}
		switch st {
		case foundation.AsyncStatusCompleted:
			return nil
		case foundation.AsyncStatusCanceled:
			return errors.New("canceled")
		case foundation.AsyncStatusError:
			code, _ := info.GetErrorCode()
			return ole.NewError(uintptr(uint32(code.Value)))
		}
	}
	return errors.New("no answer in 10 s")
}

func await(op *foundation.IAsyncOperation) (unsafe.Pointer, error) {
	defer op.Release()
	if err := waitFor(op); err != nil {
		return nil, err
	}
	return op.GetResults()
}

func awaitBool(op *foundation.IAsyncOperation) (bool, error) {
	defer op.Release()
	if err := waitFor(op); err != nil {
		return false, err
	}
	var b byte
	if hr, _, _ := syscall.SyscallN(op.VTable().GetResults, uintptr(unsafe.Pointer(op)), uintptr(unsafe.Pointer(&b))); hr != 0 {
		return false, ole.NewError(hr)
	}
	return b != 0, nil
}

var procStreamOverRandomAccessStream = windows.NewLazySystemDLL("shcore.dll").NewProc("CreateStreamOverRandomAccessStream")

// readStream reads a Windows Runtime stream to its end, as an IStream.
func readStream(stream *ole.IUnknown) ([]byte, error) {
	var is *ole.IUnknown
	iidIStream := ole.NewGUID("0000000c-0000-0000-c000-000000000046")
	if hr, _, _ := procStreamOverRandomAccessStream.Call(uintptr(unsafe.Pointer(stream)), uintptr(unsafe.Pointer(iidIStream)), uintptr(unsafe.Pointer(&is))); hr != 0 {
		return nil, ole.NewError(hr)
	}
	defer is.Release()
	var out []byte
	buf := make([]byte, 64<<10)
	for {
		var n uint32
		// ISequentialStream.Read; S_FALSE is the end.
		err := call(is, 3, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), uintptr(unsafe.Pointer(&n)))
		var oe *ole.OleError
		end := errors.As(err, &oe) && oe.Code() == 1
		if err != nil && !end {
			return nil, err
		}
		out = append(out, buf[:n]...)
		if n == 0 || end {
			return out, nil
		}
	}
}

// A session published late, after its item began, tells where the player
// is once it is open: Windows dates the timeline when it is told, and
// opening the session takes time (84 and 207 ms on a desktop). The test
// keeps the session's thread busy across the moment the session is due, as
// a slow open does.
func TestALateSessionTellsWhereThePlayerIsWhenItOpens(t *testing.T) {
	if os.Getenv("SPYTIFY_FAKE_SESSION") == "" {
		t.Skip("publishes a media session, which the keyboard's media keys may reach while it lasts: set SPYTIFY_FAKE_SESSION=1")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.RoInitialize(1); err != nil {
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			t.Fatal(err)
		}
	}
	const lag = 1500 * time.Millisecond
	began := time.Now()
	s, err := openSession(fake.Behavior{SessionLagMs: lag.Milliseconds()}, func(string) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	s.update(meta.Event{Kind: meta.StatusChanged, Status: meta.Playing, PositionMs: -1})
	s.update(meta.Event{Kind: meta.TrackChanged, Track: meta.TrackInfo{Title: "Late Song", Artists: []string{"Fake Artist"}, LengthMs: 61000}, PositionMs: 0})
	playing := time.Now()
	time.Sleep(time.Until(began.Add(lag - 200*time.Millisecond)))
	busy := make(chan error, 1)
	go func() { busy <- s.do(func() error { time.Sleep(600 * time.Millisecond); return nil }) }()

	m := sessionManager(t)
	defer m.Release()
	sess := waitForSession(t, m, true)
	defer sess.Release()
	var pos, length time.Duration
	var updated time.Time
	for deadline := time.Now().Add(3 * time.Second); length != 61*time.Second; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("the timeline is %v long, not the item's 61s", length)
		}
		pos, length, updated = readTimeline(t, sess)
	}
	<-busy
	if was := updated.Sub(playing); pos < was-150*time.Millisecond || pos > was+150*time.Millisecond {
		t.Errorf("the session says %v, dated %s, where the player was at %v", pos, updated.Format("15:04:05.000"), was)
	}
}
