//go:build windows

package meta

import (
	"errors"
	"fmt"
	"runtime"
	"runtime/debug"
	"slices"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"github.com/saltosystems/winrt-go/windows/media/control"

	"github.com/spytify/spytify/pkg/proto"
)

// The media session's read gives what the session says (#816): its app id,
// its status, where it is (its position, as of its last update, a Windows
// date) and how long the item is (from its start to its end, as the
// session counts them), its title, artist, album, album artist and track
// number, and its thumbnail. A status other than playing or paused is
// stopped.
func TestAMediaSessionIsReadWhole(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	updated := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	const second = 10_000_000 // a Windows Runtime span counts 100 ns
	timeline := &fakeTimeline{
		fakeCOM:  fakeCOM{vtbl: unsafe.Pointer(&fakeTimelineVtbl)},
		start:    5 * second,
		end:      5*second + 184_864*second/1000,
		position: 62_500 * second / 1000,
		updated:  updated.UnixNano()/100 + 116444736000000000,
	}
	thumb := &fakeCOM{vtbl: unsafe.Pointer(&fakeThumbnailVtbl)}
	props := &fakeCOM{vtbl: unsafe.Pointer(&fakePropertiesVtbl), next: thumb}
	op := &fakeCOM{vtbl: unsafe.Pointer(&fakeObjectOpVtbl), info: &fakeCOM{vtbl: unsafe.Pointer(&fakeDoneInfoVtbl)}, next: props}
	playback := &fakeCOM{vtbl: unsafe.Pointer(&fakeStatusInfoVtbl)}
	session := &fakeMediaSession{fakeCOM: fakeCOM{vtbl: unsafe.Pointer(&fakeMediaSessionVtbl), next: op}, timeline: timeline, playback: playback}
	w := fakeSMTCThread(t, nil)
	for _, c := range []struct {
		status control.GlobalSystemMediaTransportControlsSessionPlaybackStatus
		want   string
	}{
		{control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPlaying, "playing"},
		{control.GlobalSystemMediaTransportControlsSessionPlaybackStatusPaused, "paused"},
		{control.GlobalSystemMediaTransportControlsSessionPlaybackStatusChanging, "stopped"},
	} {
		playback.answer = byte(c.status)
		var got *smtcSession
		err := w.do(func() error {
			return w.readSession((*control.GlobalSystemMediaTransportControlsSession)(unsafe.Pointer(session)), &got)
		})
		if err != nil || got == nil {
			t.Fatalf("status %d: read %+v, %v", c.status, got, err)
		}
		want := smtcSession{
			App: "Fake.Player", Status: c.want, Position: 62500 * time.Millisecond, Updated: updated, Length: 184864 * time.Millisecond,
			Title: "Title", Artist: "Artist", Album: "Album", AlbumArtist: "Album Artist", TrackNumber: 7,
		}
		if !got.Updated.Equal(want.Updated) {
			t.Errorf("status %d: updated %v, want %v", c.status, got.Updated, want.Updated)
		}
		th := got.Thumbnail
		got.Thumbnail, got.Updated, want.Updated = nil, time.Time{}, time.Time{}
		if fmt.Sprintf("%+v", *got) != fmt.Sprintf("%+v", want) {
			t.Errorf("status %d: read\n%+v\nwant\n%+v", c.status, *got, want)
		}
		if th == nil {
			t.Errorf("status %d: the session's thumbnail is not kept", c.status)
		}
	}
	runtime.KeepAlive(session)
}

// Each player command reaches its own method of the session; restart sets
// the position back to 0. A command the session has no method for is
// unsupported and sends nothing, and one the player says no to is refused
// (#816).
func TestEachPlayerCommandReachesItsMethod(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	info := &fakeCOM{vtbl: unsafe.Pointer(&fakeDoneInfoVtbl)}
	op := &fakeCOM{vtbl: unsafe.Pointer(&fakeBoolOpVtbl), info: info, answer: 1}
	session := &fakeMediaSession{fakeCOM: fakeCOM{vtbl: unsafe.Pointer(&fakeMediaSessionVtbl), next: op}}
	list := &fakeCOM{vtbl: unsafe.Pointer(&fakeListVtbl), next: &session.fakeCOM}
	manager := &fakeCOM{vtbl: unsafe.Pointer(&fakeManagerVtbl), next: list}
	w := fakeSMTCThread(t, manager)
	for _, c := range []struct {
		cmd  proto.PlayerCmd
		want string
	}{
		{proto.CmdPlay, "TryPlayAsync"},
		{proto.CmdPause, "TryPauseAsync"},
		{proto.CmdNext, "TrySkipNextAsync"},
		{proto.CmdPrevious, "TrySkipPreviousAsync"},
		{proto.CmdRestart, "TryChangePlaybackPositionAsync(0)"},
	} {
		session.calls = nil
		if err := w.control([]string{"fake.player"}, c.cmd); err != nil {
			t.Errorf("%s: %v", c.cmd, err)
		}
		if !slices.Equal(session.calls, []string{c.want}) {
			t.Errorf("%s called %q, want %s", c.cmd, session.calls, c.want)
		}
	}
	session.calls = nil
	if err := w.control([]string{"fake.player"}, "rewind"); !errors.Is(err, ErrUnsupported) || len(session.calls) != 0 {
		t.Errorf("rewind: %v, called %q", err, session.calls)
	}
	op.answer = 0
	if err := w.control([]string{"fake.player"}, proto.CmdNext); !errors.Is(err, errRefused) {
		t.Errorf("a command the player says no to: %v, want errRefused", err)
	}
	runtime.KeepAlive(manager)
}

// A call the player answers is awaited by its status: done once it says
// completed, however many looks that takes; a call canceled, or one that
// failed, gives its error rather than a result (#816).
func TestACallIsAwaitedByItsStatus(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	growStack(64)
	for _, c := range []struct {
		name string
		info *fakeCOM
		want func(error) bool
	}{
		{"completed after 3 looks", &fakeCOM{vtbl: unsafe.Pointer(&fakeLaterInfoVtbl), answer: 3}, func(err error) bool { return err == nil }},
		{"canceled", &fakeCOM{vtbl: unsafe.Pointer(&fakeCanceledInfoVtbl)}, func(err error) bool { return err != nil && strings.Contains(err.Error(), "canceled") }},
		{"failed", &fakeCOM{vtbl: unsafe.Pointer(&fakeFailedInfoVtbl)}, func(err error) bool {
			var oe *ole.OleError
			return errors.As(err, &oe) && oe.Code() == fakeCallError
		}},
	} {
		op := &fakeCOM{vtbl: unsafe.Pointer(&fakeObjectOpVtbl), info: c.info}
		if err := waitFor((*foundation.IAsyncOperation)(unsafe.Pointer(op))); !c.want(err) {
			t.Errorf("%s: %v", c.name, err)
		}
		runtime.KeepAlive(op)
	}
}

// A call the player never answers is canceled after smtcCallTimeout, 10 s,
// and gives an error: a player that hangs does not hang the watch (#816).
func TestACallThePlayerNeverAnswersIsCanceled(t *testing.T) {
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	growStack(64)
	info := &fakeCOM{vtbl: unsafe.Pointer(&fakeNeverInfoVtbl)}
	op := &fakeCOM{vtbl: unsafe.Pointer(&fakeObjectOpVtbl), info: info}
	fakeCancels.Store(0)
	start := time.Now()
	err := waitFor((*foundation.IAsyncOperation)(unsafe.Pointer(op)))
	took := time.Since(start)
	if err == nil || !strings.Contains(err.Error(), "no answer in 10s") || fakeCancels.Load() != 1 || took < smtcCallTimeout {
		t.Fatalf("after %v: %v, canceled %d times", took, err, fakeCancels.Load())
	}
	runtime.KeepAlive(op)
}

// fakeSMTCThread is a media session API of its own, on its own thread, as
// newSMTCAPI makes it, with manager as its session manager when not nil.
// Its stack is made large first: see emptySession.
func fakeSMTCThread(t *testing.T, manager *fakeCOM) *winSMTC {
	t.Helper()
	w := &winSMTC{calls: make(chan func())}
	if manager != nil {
		w.manager = (*control.GlobalSystemMediaTransportControlsSessionManager)(unsafe.Pointer(manager))
	}
	started := make(chan error)
	go func() {
		growStack(64)
		w.run(started)
	}()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { close(w.calls) })
	return w
}

// fakeMediaSession is a fakeCOM session: next is what its commands and its
// media properties give, an operation; timeline and playback are its
// timeline and playback info; calls lists the commands it was sent.
type fakeMediaSession struct {
	fakeCOM
	timeline *fakeTimeline
	playback *fakeCOM
	calls    []string
}

// fakeTimeline is a fakeCOM timeline, in Windows Runtime units.
type fakeTimeline struct {
	fakeCOM
	start, end, position, updated int64
}

// fakeCallError is the error a failed call says.
const fakeCallError = 0x80070005 // E_ACCESSDENIED

// fakeCancels counts the calls canceled.
var fakeCancels atomic.Int32

func fakeCommand(name string) uintptr {
	return syscall.NewCallback(func(this *fakeMediaSession, out **fakeCOM) uintptr {
		this.calls = append(this.calls, name)
		*out = this.next
		return 0
	})
}

func fakeString(s string) uintptr {
	return syscall.NewCallback(func(this *fakeCOM, out *ole.HString) uintptr {
		h, err := ole.NewHString(s)
		if err != nil {
			return 0x80004005 // E_FAIL
		}
		*out = h
		return 0
	})
}

func fakeInt64(get func(*fakeTimeline) int64) uintptr {
	return syscall.NewCallback(func(this *fakeTimeline, out *int64) uintptr {
		*out = get(this)
		return 0
	})
}

func fakeAsyncStatus(status func(*fakeCOM) foundation.AsyncStatus) uintptr {
	return syscall.NewCallback(func(this *fakeCOM, out *foundation.AsyncStatus) uintptr {
		*out = status(this)
		return 0
	})
}

// The callbacks are made once: the runtime allows a program 2000 of them.
var (
	fakeMediaSessionVtbl = struct {
		ole.IInspectableVtbl
		GetSourceAppUserModelId        uintptr
		TryGetMediaPropertiesAsync     uintptr
		GetTimelineProperties          uintptr
		GetPlaybackInfo                uintptr
		TryPlayAsync                   uintptr
		TryPauseAsync                  uintptr
		TryStopAsync                   uintptr
		TryRecordAsync                 uintptr
		TryFastForwardAsync            uintptr
		TryRewindAsync                 uintptr
		TrySkipNextAsync               uintptr
		TrySkipPreviousAsync           uintptr
		TryChangeChannelUpAsync        uintptr
		TryChangeChannelDownAsync      uintptr
		TryTogglePlayPauseAsync        uintptr
		TryChangeAutoRepeatModeAsync   uintptr
		TryChangePlaybackRateAsync     uintptr
		TryChangeShuffleActiveAsync    uintptr
		TryChangePlaybackPositionAsync uintptr
	}{
		IInspectableVtbl:           fakeInspectable(fakeRef),
		GetSourceAppUserModelId:    fakeSessionVtbl.GetSourceAppUserModelId,
		TryGetMediaPropertiesAsync: fakeNext,
		GetTimelineProperties: syscall.NewCallback(func(this *fakeMediaSession, out **fakeTimeline) uintptr {
			*out = this.timeline
			return 0
		}),
		GetPlaybackInfo: syscall.NewCallback(func(this *fakeMediaSession, out **fakeCOM) uintptr {
			*out = this.playback
			return 0
		}),
		TryPlayAsync:         fakeCommand("TryPlayAsync"),
		TryPauseAsync:        fakeCommand("TryPauseAsync"),
		TryStopAsync:         fakeCommand("TryStopAsync"),
		TrySkipNextAsync:     fakeCommand("TrySkipNextAsync"),
		TrySkipPreviousAsync: fakeCommand("TrySkipPreviousAsync"),
		TryChangePlaybackPositionAsync: syscall.NewCallback(func(this *fakeMediaSession, pos uintptr, out **fakeCOM) uintptr {
			this.calls = append(this.calls, fmt.Sprintf("TryChangePlaybackPositionAsync(%d)", int64(pos)))
			*out = this.next
			return 0
		}),
	}

	// fakeStatusInfoVtbl is a playback info whose status is its answer.
	fakeStatusInfoVtbl = struct {
		ole.IInspectableVtbl
		GetControls       uintptr
		GetPlaybackStatus uintptr
	}{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetPlaybackStatus: syscall.NewCallback(func(this *fakeCOM, out *control.GlobalSystemMediaTransportControlsSessionPlaybackStatus) uintptr {
			*out = control.GlobalSystemMediaTransportControlsSessionPlaybackStatus(this.answer)
			return 0
		}),
	}

	fakeTimelineVtbl = struct {
		ole.IInspectableVtbl
		GetStartTime       uintptr
		GetEndTime         uintptr
		GetMinSeekTime     uintptr
		GetMaxSeekTime     uintptr
		GetPosition        uintptr
		GetLastUpdatedTime uintptr
	}{
		IInspectableVtbl:   fakeInspectable(fakeRef),
		GetStartTime:       fakeInt64(func(tl *fakeTimeline) int64 { return tl.start }),
		GetEndTime:         fakeInt64(func(tl *fakeTimeline) int64 { return tl.end }),
		GetPosition:        fakeInt64(func(tl *fakeTimeline) int64 { return tl.position }),
		GetLastUpdatedTime: fakeInt64(func(tl *fakeTimeline) int64 { return tl.updated }),
	}

	// fakePropertiesVtbl is a session's media properties; its thumbnail is
	// its next.
	fakePropertiesVtbl = struct {
		ole.IInspectableVtbl
		GetTitle           uintptr
		GetSubtitle        uintptr
		GetAlbumArtist     uintptr
		GetArtist          uintptr
		GetAlbumTitle      uintptr
		GetTrackNumber     uintptr
		GetGenres          uintptr
		GetAlbumTrackCount uintptr
		GetPlaybackType    uintptr
		GetThumbnail       uintptr
	}{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetTitle:         fakeString("Title"),
		GetSubtitle:      fakeString("Subtitle"),
		GetAlbumArtist:   fakeString("Album Artist"),
		GetArtist:        fakeString("Artist"),
		GetAlbumTitle:    fakeString("Album"),
		GetTrackNumber: syscall.NewCallback(func(this *fakeCOM, out *int32) uintptr {
			*out = 7
			return 0
		}),
		GetThumbnail: fakeNext,
	}

	fakeThumbnailVtbl = struct{ ole.IInspectableVtbl }{fakeInspectable(fakeRef)}

	// fakeObjectOpVtbl is an operation whose result is its next.
	fakeObjectOpVtbl = foundation.IAsyncOperationVtbl{IInspectableVtbl: fakeInspectable(fakeRef), GetResults: fakeNext}

	// The calls' infos count each Cancel: a call not answered in time is
	// canceled.
	fakeCancel = syscall.NewCallback(func(this *fakeCOM) uintptr {
		fakeCancels.Add(1)
		return 0
	})

	fakeDoneInfoVtbl = foundation.IAsyncInfoVtbl{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetStatus:        fakeAsyncStatus(func(*fakeCOM) foundation.AsyncStatus { return foundation.AsyncStatusCompleted }),
		Cancel:           fakeCancel,
	}

	// fakeLaterInfoVtbl says started for as many looks as its answer, then
	// completed.
	fakeLaterInfoVtbl = foundation.IAsyncInfoVtbl{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetStatus: fakeAsyncStatus(func(this *fakeCOM) foundation.AsyncStatus {
			if this.answer > 0 {
				this.answer--
				return foundation.AsyncStatusStarted
			}
			return foundation.AsyncStatusCompleted
		}),
		Cancel: fakeCancel,
	}

	fakeCanceledInfoVtbl = foundation.IAsyncInfoVtbl{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetStatus:        fakeAsyncStatus(func(*fakeCOM) foundation.AsyncStatus { return foundation.AsyncStatusCanceled }),
		Cancel:           fakeCancel,
	}

	fakeFailedInfoVtbl = foundation.IAsyncInfoVtbl{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetStatus:        fakeAsyncStatus(func(*fakeCOM) foundation.AsyncStatus { return foundation.AsyncStatusError }),
		GetErrorCode: syscall.NewCallback(func(this *fakeCOM, out *foundation.HResult) uintptr {
			code := uint32(fakeCallError)
			out.Value = int32(code)
			return 0
		}),
		Cancel: fakeCancel,
	}

	fakeNeverInfoVtbl = foundation.IAsyncInfoVtbl{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetStatus:        fakeAsyncStatus(func(*fakeCOM) foundation.AsyncStatus { return foundation.AsyncStatusStarted }),
		Cancel:           fakeCancel,
	}
)
