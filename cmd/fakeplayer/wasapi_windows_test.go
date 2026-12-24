package main

import (
	"context"
	"os"
	"runtime"
	"testing"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/pcm"
)

var (
	iidIAudioSessionManager2 = ole.NewGUID("77AA99A0-1BD6-484F-8BC7-2C654C9A9B6F")
	iidIAudioSessionControl2 = ole.NewGUID("BFB7FF88-7239-4FC9-8FA2-07C950BE9C6D")
)

// sessionState is the state of this process's audio session on dev, as the
// Volume Mixer lists it: 0 inactive, 1 active, -1 when it has none.
func sessionState(t *testing.T, dev *ole.IUnknown) int {
	t.Helper()
	mgr, err := callObject(dev, 3, uintptr(unsafe.Pointer(iidIAudioSessionManager2)), clsctxAll, 0)
	if err != nil {
		t.Fatalf("session manager: %v", err)
	}
	defer mgr.Release()
	list, err := callObject(mgr, 5)
	if err != nil {
		t.Fatalf("sessions: %v", err)
	}
	defer list.Release()
	var n int32
	if err := call(list, 3, uintptr(unsafe.Pointer(&n))); err != nil {
		t.Fatal(err)
	}
	for i := range n {
		ctl, err := callObject(list, 4, uintptr(i))
		if err != nil {
			t.Fatal(err)
		}
		disp, err := ctl.QueryInterface(iidIAudioSessionControl2)
		ctl.Release()
		if err != nil {
			t.Fatal(err)
		}
		// go-ole types what QueryInterface gives as IDispatch; it is the
		// session control.
		ctl2 := (*ole.IUnknown)(unsafe.Pointer(disp))
		var pid uint32
		var state int32
		err = call(ctl2, 14, uintptr(unsafe.Pointer(&pid)))
		if err == nil && int(pid) == os.Getpid() {
			err = call(ctl2, 3, uintptr(unsafe.Pointer(&state)))
			ctl2.Release()
			if err != nil {
				t.Fatal(err)
			}
			return int(state)
		}
		ctl2.Release()
	}
	return -1
}

// The player plays silence (nothing is heard) to an output: its
// audio session is then listed, active, as the Volume Mixer shows it. A
// format change opens another stream, and a pause stops the stream, so the
// session goes inactive. It opens a stream on someone's output, so it runs
// only with SPYTIFY_FAKE_DEVICE set to part of that output's name, such as
// "CABLE Input".
func TestThePlayerHasAnAudioSessionThatAPauseStops(t *testing.T) {
	device := os.Getenv("SPYTIFY_FAKE_DEVICE")
	if device == "" {
		t.Skip("set SPYTIFY_FAKE_DEVICE to part of an output's name: the test plays silence to it")
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		if oe, ok := err.(*ole.OleError); !ok || oe.Code() != 1 {
			t.Fatal(err)
		}
	}
	w, err := openWASAPI(device)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	t.Logf("playing silence to %s", w.deviceName)
	ctx := context.Background()
	for _, f := range []pcm.Format{{Rate: 44100, Channels: 2, Sample: pcm.S16LE}, {Rate: 48000, Channels: 1, Sample: pcm.F32LE}} {
		// 300 ms, as 30 chunks.
		for range 30 {
			if err := w.write(ctx, capture.Chunk{Format: f, Data: make([]byte, f.FramesFromMs(10)*int64(f.FrameBytes()))}); err != nil {
				t.Fatalf("%s: %v", f, err)
			}
		}
		if w.format != f {
			t.Fatalf("the stream is %s, want %s", w.format, f)
		}
		if st := sessionState(t, w.device); st != 1 {
			t.Fatalf("%s: session state %d, want 1 (active)", f, st)
		}
	}
	deadline := time.Now().Add(bufferDuration + idleStop + 2*time.Second)
	for sessionState(t, w.device) != 0 {
		if time.Now().After(deadline) {
			t.Fatal("the session is still active after the stream got nothing")
		}
		time.Sleep(100 * time.Millisecond)
	}
	w.mu.Lock()
	running := w.running
	w.mu.Unlock()
	if running {
		t.Error("the stream still runs")
	}
}
