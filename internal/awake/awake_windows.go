package awake

import (
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	kernel32           = windows.NewLazySystemDLL("kernel32.dll")
	powerCreateRequest = kernel32.NewProc("PowerCreateRequest")
	powerSetRequest    = kernel32.NewProc("PowerSetRequest")
)

const (
	powerRequestContextSimpleString = 0x1 // POWER_REQUEST_CONTEXT_SIMPLE_STRING
	powerRequestSystemRequired      = 1   // PowerRequestSystemRequired
)

// reasonContext is REASON_CONTEXT with a simple string. Its union also has a
// detailed reason, larger than the string: the padding stands for the rest.
type reasonContext struct {
	version uint32
	flags   uint32
	reason  *uint16
	_       [2]uintptr
}

// Hold keeps Windows awake until release is called, with a power request:
// unlike SetThreadExecutionState, it belongs to no thread, which Go would
// not keep.
func Hold() (release func(), err error) {
	text, err := windows.UTF16PtrFromString(reason)
	if err != nil {
		return nil, err
	}
	rc := &reasonContext{flags: powerRequestContextSimpleString, reason: text}
	r, _, e := powerCreateRequest.Call(uintptr(unsafe.Pointer(rc)))
	runtime.KeepAlive(rc)
	h := windows.Handle(r)
	if h == windows.InvalidHandle || h == 0 {
		return nil, fmt.Errorf("PowerCreateRequest: %w", e)
	}
	if ok, _, e := powerSetRequest.Call(uintptr(h), powerRequestSystemRequired); ok == 0 {
		windows.CloseHandle(h)
		return nil, fmt.Errorf("PowerSetRequest: %w", e)
	}
	// Closing the handle ends its request.
	return sync.OnceFunc(func() { windows.CloseHandle(h) }), nil
}
