//go:build windows

package meta

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sync"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/saltosystems/winrt-go/windows/media/control"
	"github.com/saltosystems/winrt-go/windows/storage/streams"
	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/target"
)

// The poller loads the media session API and reports a player that is not
// running: no session, no error.
func TestSMTCPollerRunsOnWindows(t *testing.T) {
	var mu sync.Mutex
	var logs []string
	m := NewSMTC()
	m.Logf = func(format string, args ...any) {
		mu.Lock()
		defer mu.Unlock()
		logs = append(logs, fmt.Sprintf(format, args...))
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"spytify-no-such-player"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	for len(got) < 2 {
		select {
		case ev := <-events:
			got = append(got, ev)
		case <-ctx.Done():
			t.Fatalf("no poll in 60 s; got %+v", got)
		}
	}
	if got[0].Kind != TrackChanged || !got[0].Track.Empty() || got[1].Kind != StatusChanged || got[1].Status != Stopped {
		t.Fatalf("first events = %+v", got)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(logs) > 0 {
		t.Fatalf("poller errors: %v", logs)
	}
}

// The checks find the media session API answering, as on every Windows 10
// and 11 install with its media features.
func TestSMTCAnswersOnWindows(t *testing.T) {
	if err := SMTCAnswers(); err != nil {
		t.Fatal(err)
	}
}

// A session that answers its timeline with nothing and no error is a read
// with no timeline, not a crash of the recorder (#933).
func TestSMTCSessionWithNoTimeline(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	growStack(64)
	r := &smtcSession{}
	if err := readTimeline(emptySession, r); !errors.Is(err, errNoTimeline) {
		t.Fatalf("readTimeline = %v, want errNoTimeline; session %+v", err, r)
	}
}

// A session that answers its playback info with nothing and no error is a
// read with no playback info, not a crash of the recorder (#967). It is
// read on the API's thread, as the recorder reads it.
func TestSMTCSessionWithNoPlaybackInfo(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	r := &smtcSession{Status: "stopped"}
	err := sharedSMTC(t).do(func() error {
		growStack(64)
		return readPlaybackStatus(emptySession, r)
	})
	if !errors.Is(err, errNoPlaybackInfo) {
		t.Fatalf("readPlaybackStatus = %v, want errNoPlaybackInfo; session %+v", err, r)
	}
}

// A session that answers its timeline with nothing is still read for what
// it says of itself, its app id and its state: the report of a session with
// no timeline gives them (#945).
func TestASessionWithNoTimelineIsReadWithItsAppAndState(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	info := &fakeCOM{vtbl: unsafe.Pointer(&fakePlayingInfoVtbl)}
	session := &fakeCOM{vtbl: unsafe.Pointer(&fakeNoTimelineSessionVtbl), next: info}
	w := sharedSMTC(t)
	var got *smtcSession
	err := w.do(func() error {
		growStack(64)
		return w.readSession((*control.GlobalSystemMediaTransportControlsSession)(unsafe.Pointer(session)), &got)
	})
	runtime.KeepAlive(session)
	if !errors.Is(err, errNoTimeline) || got == nil || got.App != "Fake.Player" || got.Status != "playing" {
		t.Fatalf("read %+v, %v; want app Fake.Player, playing, and errNoTimeline", got, err)
	}
}

// The media sessions check lists the sessions there are through the media
// session API itself, and finds none of a player that does not run (#960).
func TestSMTCSessionOfOnWindows(t *testing.T) {
	found, _, err := SMTCSessionOf(target.Target{ProcessNames: []string{"spytify-no-such-player"}})
	if err != nil || found {
		t.Fatalf("SMTCSessionOf = %v, %v; want no session and no error", found, err)
	}
}

// emptySession is a media session made in Go: its getters answer S_OK and
// nothing. Its methods are callbacks, and the bindings give each one the
// address of its answer on the caller's stack. Should that stack move as
// a callback starts, the address is not moved with it: it is passed on as
// a number, which the runtime does not adjust. The callback then writes
// to the old stack and the caller reads nil, as it did under -race, whose
// larger frames take a new goroutine's stack to its end within the call.
// A test that calls it grows the stack first, on the goroutine that
// calls, and stops the GC, which would shrink it.
//
// The callbacks are made once, since the runtime allows a program 2000 of
// them, and the objects are on no stack.
var (
	emptyRef    = syscall.NewCallback(func(this unsafe.Pointer) uintptr { return 1 })
	emptyAnswer = syscall.NewCallback(func(this, out unsafe.Pointer) uintptr { return 0 })

	emptySessionVtbl = struct {
		ole.IInspectableVtbl
		GetSourceAppUserModelId    uintptr
		TryGetMediaPropertiesAsync uintptr
		GetTimelineProperties      uintptr
		GetPlaybackInfo            uintptr
	}{
		IInspectableVtbl: ole.IInspectableVtbl{IUnknownVtbl: ole.IUnknownVtbl{
			QueryInterface: syscall.NewCallback(func(this, iid unsafe.Pointer, out *unsafe.Pointer) uintptr {
				*out = this
				return 0
			}),
			AddRef:  emptyRef,
			Release: emptyRef,
		}},
		GetTimelineProperties: emptyAnswer,
		GetPlaybackInfo:       emptyAnswer,
	}
	emptySession = &control.GlobalSystemMediaTransportControlsSession{IUnknown: ole.IUnknown{RawVTable: (*any)(unsafe.Pointer(&emptySessionVtbl))}}

	// fakeNoTimelineSessionVtbl is a fakeCOM session that names itself
	// Fake.Player, gives its next as its playback info, and answers its
	// timeline with nothing.
	fakeNoTimelineSessionVtbl = struct {
		ole.IInspectableVtbl
		GetSourceAppUserModelId    uintptr
		TryGetMediaPropertiesAsync uintptr
		GetTimelineProperties      uintptr
		GetPlaybackInfo            uintptr
	}{
		IInspectableVtbl:        fakeInspectable(fakeRef),
		GetSourceAppUserModelId: fakeSessionVtbl.GetSourceAppUserModelId,
		GetTimelineProperties:   emptyAnswer,
		GetPlaybackInfo:         fakeNext,
	}

	// fakePlayingInfoVtbl is a fakeCOM playback info that says playing.
	fakePlayingInfoVtbl = struct {
		ole.IInspectableVtbl
		GetControls       uintptr
		GetPlaybackStatus uintptr
	}{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetPlaybackStatus: syscall.NewCallback(func(this *fakeCOM, out *control.GlobalSystemMediaTransportControlsSessionPlaybackStatus) uintptr {
			*out = control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPlaying
			return 0
		}),
	}
)

// growStack uses n KB of stack. The goroutine's stack stays at least that
// large until the GC shrinks it.
//
//go:noinline
func growStack(n int) byte {
	var b [1024]byte
	b[n%len(b)] = byte(n)
	if n > 0 {
		b[0] = growStack(n - 1)
	}
	return b[0] + b[n%len(b)]
}

// A command finds no session: no player, rather than an API that failed.
func TestSMTCControlRunsOnWindows(t *testing.T) {
	m := NewSMTC()
	m.Target(target.Target{ProcessNames: []string{"spytify-no-such-player"}})
	if err := m.Control("next"); !errors.Is(err, ErrNoPlayer) {
		t.Fatalf("next with no player: %v", err)
	}
}

// A thumbnail, as a player hands one over, is read whole: here a stream
// reference over a file, which Windows opens the same way. A newer read
// of the session makes it stale.
func TestSMTCReadsAThumbnail(t *testing.T) {
	src := filepath.Join(t.TempDir(), "cover.jpg")
	want := make([]byte, 70000)
	for i := range want {
		want[i] = byte(i * 7)
	}
	if err := os.WriteFile(src, want, 0o600); err != nil {
		t.Fatal(err)
	}
	w := sharedSMTC(t)
	var gen uint64
	err := w.do(func() error {
		stream, err := randomAccessStreamOnFile(src)
		if err != nil {
			return fmt.Errorf("stream on the file: %w", err)
		}
		defer stream.Release()
		ref, err := streamReference(stream)
		if err != nil {
			return fmt.Errorf("stream reference: %w", err)
		}
		w.gen++
		if w.thumb != nil {
			w.thumb.Release()
		}
		w.thumb, gen = ref, w.gen
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := w.readThumbnail(gen)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("read %d bytes, want %d", len(got), len(want))
	}
	if _, err := w.session([]string{"spytify-no-such-player"}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.readThumbnail(gen); err == nil {
		t.Fatal("a cover was read after the session was read again")
	}
}

func sharedSMTC(t *testing.T) *winSMTC {
	t.Helper()
	api, err := newSMTCAPI()
	if err != nil {
		t.Fatal(err)
	}
	return api.(*winSMTC)
}

// smtcAppIDs lists the media sessions' app ids.
func smtcAppIDs() ([]string, error) {
	api, err := newSMTCAPI()
	if err != nil {
		return nil, err
	}
	w := api.(*winSMTC)
	var ids []string
	err = w.do(func() error {
		m, err := w.sessionManager()
		if err != nil {
			return err
		}
		list, err := m.GetSessions()
		if err != nil {
			return err
		}
		defer list.Release()
		n, err := list.GetSize()
		if err != nil {
			return err
		}
		for i := range n {
			p, err := list.GetAt(i)
			if err != nil {
				return err
			}
			s := (*control.GlobalSystemMediaTransportControlsSession)(p)
			id, err := s.GetSourceAppUserModelId()
			s.Release()
			if err != nil {
				return err
			}
			ids = append(ids, id)
		}
		return nil
	})
	return ids, err
}

var (
	procCreateRandomAccessStreamOnFile = windows.NewLazySystemDLL("shcore.dll").NewProc("CreateRandomAccessStreamOnFile")

	iidIRandomAccessStream                = ole.NewGUID("905a0fe1-bc53-11df-8c49-001e4fc686da")
	iidIRandomAccessStreamReferenceStatic = ole.NewGUID("857309dc-3fbf-4e7d-986f-ef3b1a07a964")
)

// randomAccessStreamOnFile opens path for reading as a Windows Runtime
// stream.
func randomAccessStreamOnFile(path string) (*ole.IUnknown, error) {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	var s *ole.IUnknown
	// FileAccessMode.Read is 0.
	hr, _, _ := procCreateRandomAccessStreamOnFile.Call(uintptr(unsafe.Pointer(p)), 0, uintptr(unsafe.Pointer(iidIRandomAccessStream)), uintptr(unsafe.Pointer(&s)))
	if hr != 0 {
		return nil, ole.NewError(hr)
	}
	return s, nil
}

// streamReference is RandomAccessStreamReference.CreateFromStream(stream).
func streamReference(stream *ole.IUnknown) (*streams.IRandomAccessStreamReference, error) {
	f, err := ole.RoGetActivationFactory("Windows.Storage.Streams.RandomAccessStreamReference", iidIRandomAccessStreamReferenceStatic)
	if err != nil {
		return nil, err
	}
	defer f.Release()
	// CreateFromStream follows IInspectable's six methods, CreateFromFile
	// and CreateFromUri.
	create := (*[9]uintptr)(unsafe.Pointer(f.RawVTable))[8]
	var ref *streams.IRandomAccessStreamReference
	hr, _, _ := syscall.SyscallN(create, uintptr(unsafe.Pointer(f)), uintptr(unsafe.Pointer(stream)), uintptr(unsafe.Pointer(&ref)))
	if hr != 0 {
		return nil, ole.NewError(hr)
	}
	return ref, nil
}
