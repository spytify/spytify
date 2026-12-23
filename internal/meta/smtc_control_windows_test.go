//go:build windows

package meta

import (
	"errors"
	"runtime/debug"
	"syscall"
	"testing"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/saltosystems/winrt-go/windows/foundation"
	"github.com/saltosystems/winrt-go/windows/media/control"

	"github.com/spytify/spytify/pkg/proto"
)

// A command the player accepts answers true. The runtime can move the
// stack while that answer is on it, as the operation is released: the
// answer must not sit where the runtime looks for pointers, or it stops
// the recorder with "invalid pointer found on stack" (#968). The reports
// show the runtime shrinking the stack at that point; here the release
// grows it, which moves it the same way. A refusal is false.
func TestSMTCCommandSurvivesTheStackMoving(t *testing.T) {
	if err := playMovingTheStack(t, 1); err != nil {
		t.Fatalf("accepted: %v", err)
	}
	if err := playMovingTheStack(t, 0); !errors.Is(err, errRefused) {
		t.Fatalf("refused: %v, want errRefused", err)
	}
}

// playMovingTheStack sends play to the one session of a fake media
// session API. The command's operation completes with answer, and the
// stack grows as the operation is released.
func playMovingTheStack(t *testing.T, answer byte) error {
	t.Helper()
	info := &fakeCOM{vtbl: unsafe.Pointer(&fakeMovingInfoVtbl)}
	op := &fakeCOM{vtbl: unsafe.Pointer(&fakeBoolOpVtbl), info: info, answer: answer}
	session := &fakeCOM{vtbl: unsafe.Pointer(&fakeSessionVtbl), next: op}
	list := &fakeCOM{vtbl: unsafe.Pointer(&fakeListVtbl), next: session}
	manager := &fakeCOM{vtbl: unsafe.Pointer(&fakeManagerVtbl), next: list}

	// The other callbacks write what they answer where the caller asked,
	// on the stack. Should the stack move as one of them starts, the
	// runtime would not move that address with it: the stack is made
	// large first, and the GC is kept from shrinking it, so that only the
	// release moves it.
	defer debug.SetGCPercent(debug.SetGCPercent(-1))
	w := &winSMTC{calls: make(chan func()), manager: (*control.GlobalSystemMediaTransportControlsSessionManager)(unsafe.Pointer(manager))}
	started := make(chan error)
	go func() {
		useStack(64)
		w.run(started)
	}()
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	defer close(w.calls)
	return w.control([]string{"fake.player"}, proto.CmdPlay)
}

// useStack uses n KB of stack, more than a goroutine starts with.
//
//go:noinline
func useStack(n int) byte {
	var b [1024]byte
	b[n%len(b)] = byte(n)
	if n > 0 {
		b[0] = useStack(n - 1)
	}
	return b[0] + b[n%len(b)]
}

// fakeCOM is a COM object made in Go, whose methods are the callbacks of
// its vtable. Reference counts are not kept.
type fakeCOM struct {
	vtbl unsafe.Pointer
	// info answers QueryInterface for IAsyncInfo; the object itself
	// answers every other interface.
	info *fakeCOM
	// next is the object a getter gives.
	next *fakeCOM
	// answer is the boolean GetResults gives.
	answer byte
}

// The callbacks are made once: the runtime allows a program 2000 of them.
var (
	iidAsyncInfo = ole.NewGUID(foundation.GUIDIAsyncInfo)

	fakeQueryInterface = syscall.NewCallback(func(this *fakeCOM, iid *ole.GUID, out **fakeCOM) uintptr {
		*out = this
		if this.info != nil && ole.IsEqualGUID(iid, iidAsyncInfo) {
			*out = this.info
		}
		return 0
	})
	fakeRef          = syscall.NewCallback(func(*fakeCOM) uintptr { return 1 })
	fakeReleaseGrows = syscall.NewCallback(func(*fakeCOM) uintptr {
		useStack(256)
		return 1
	})
	fakeNext = syscall.NewCallback(func(this *fakeCOM, out **fakeCOM) uintptr {
		*out = this.next
		return 0
	})

	fakeManagerVtbl = struct {
		ole.IInspectableVtbl
		GetCurrentSession uintptr
		GetSessions       uintptr
	}{IInspectableVtbl: fakeInspectable(fakeRef), GetSessions: fakeNext}

	fakeListVtbl = struct {
		ole.IInspectableVtbl
		GetAt   uintptr
		GetSize uintptr
	}{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetAt: syscall.NewCallback(func(this *fakeCOM, i uintptr, out **fakeCOM) uintptr {
			*out = this.next
			return 0
		}),
		GetSize: syscall.NewCallback(func(this *fakeCOM, out *uint32) uintptr {
			*out = 1
			return 0
		}),
	}

	fakeSessionVtbl = struct {
		ole.IInspectableVtbl
		GetSourceAppUserModelId    uintptr
		TryGetMediaPropertiesAsync uintptr
		GetTimelineProperties      uintptr
		GetPlaybackInfo            uintptr
		TryPlayAsync               uintptr
	}{
		IInspectableVtbl: fakeInspectable(fakeRef),
		GetSourceAppUserModelId: syscall.NewCallback(func(this *fakeCOM, out *ole.HString) uintptr {
			h, err := ole.NewHString("Fake.Player")
			if err != nil {
				return 0x80004005 // E_FAIL
			}
			*out = h
			return 0
		}),
		TryPlayAsync: fakeNext,
	}

	fakeBoolOpVtbl = foundation.IAsyncOperationVtbl{
		IInspectableVtbl: fakeInspectable(fakeRef),
		// A WinRT boolean is one byte.
		GetResults: syscall.NewCallback(func(this *fakeCOM, out *byte) uintptr {
			*out = this.answer
			return 0
		}),
	}

	fakeMovingInfoVtbl = foundation.IAsyncInfoVtbl{
		IInspectableVtbl: fakeInspectable(fakeReleaseGrows),
		GetStatus: syscall.NewCallback(func(this *fakeCOM, out *foundation.AsyncStatus) uintptr {
			*out = foundation.AsyncStatusCompleted
			return 0
		}),
	}
)

func fakeInspectable(release uintptr) ole.IInspectableVtbl {
	return ole.IInspectableVtbl{IUnknownVtbl: ole.IUnknownVtbl{QueryInterface: fakeQueryInterface, AddRef: fakeRef, Release: release}}
}
