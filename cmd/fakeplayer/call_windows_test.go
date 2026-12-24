package main

import (
	"errors"
	"fmt"
	"sync"
	"testing"

	"github.com/go-ole/go-ole"
)

// A goroutine's stack moves when it grows, and a stack address passed to
// Windows as an integer does not move with it: Windows then writes the
// result where the variable was. The calls keep what they hand Windows in
// place, at any depth of the stack.
func TestCallsGetTheirResultAtAnyDepthOfTheStack(t *testing.T) {
	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			t.Fatal(err)
		}
	}
	enum, err := ole.CreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
	if err != nil {
		t.Fatal(err)
	}
	defer enum.Release()
	var mu sync.Mutex
	var failed []string
	var wg sync.WaitGroup
	for depth := range 400 {
		wg.Add(1)
		// A new goroutine starts on a small stack, which the calls below
		// grow at some depth.
		go func() {
			defer wg.Done()
			atDepth(depth, func() {
				list, err := callObject(enum, 3, eRender, deviceStateActive)
				if err == nil && list == nil {
					mu.Lock()
					failed = append(failed, fmt.Sprint(depth))
					mu.Unlock()
					return
				}
				if list != nil {
					list.Release()
				}
			})
		}()
		wg.Wait()
	}
	if len(failed) > 0 {
		t.Fatalf("no list of outputs at %d depths of 400: %v", len(failed), failed)
	}
}

//go:noinline
func atDepth(d int, f func()) {
	if d == 0 {
		f()
		return
	}
	atDepth(d-1, f)
}
