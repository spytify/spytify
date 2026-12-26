package awake

import (
	"testing"
	"unsafe"
)

func TestWindowsTakesTheRequest(t *testing.T) {
	release, err := Hold()
	if err != nil {
		t.Fatal(err)
	}
	release()
	release() // a second release does nothing
}

// REASON_CONTEXT is 32 bytes on 64-bit Windows.
func TestReasonContextHasWindowsSize(t *testing.T) {
	if unsafe.Sizeof(uintptr(0)) != 8 {
		t.Skip("64-bit only")
	}
	if n := unsafe.Sizeof(reasonContext{}); n != 32 {
		t.Errorf("reasonContext is %d bytes, want 32", n)
	}
}
