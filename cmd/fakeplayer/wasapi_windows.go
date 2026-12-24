package main

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"golang.org/x/sys/windows"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/pcm"
)

// The WASAPI calls are made through each interface's table of methods, in
// the order of the Windows SDK's headers (mmdeviceapi.h, audioclient.h,
// propsys.h). 64-bit Windows only: an int64 argument takes one slot.
var (
	clsidMMDeviceEnumerator = ole.NewGUID("BCDE0395-E52F-467C-8E3D-C4579291692E")
	iidIMMDeviceEnumerator  = ole.NewGUID("A95664D2-9614-4F35-A746-DE8DB63617E6")
	iidIAudioClient         = ole.NewGUID("1CB9AD4C-DBFA-4C32-B178-C2F568A703B2")
	iidIAudioRenderClient   = ole.NewGUID("F294ACFC-3146-4483-A7BF-ADDCA7C260E2")

	pkeyDeviceFriendlyName = propertyKey{*ole.NewGUID("A45C254E-DF1C-4EFD-8020-67D146A850E0"), 14}

	procPropVariantClear = windows.NewLazySystemDLL("ole32.dll").NewProc("PropVariantClear")
)

const (
	eRender            = 0
	eConsole           = 0
	deviceStateActive  = 1
	clsctxAll          = 23
	audclntShared      = 0
	streamAutoConvert  = 0x80000000 // AUDCLNT_STREAMFLAGS_AUTOCONVERTPCM
	streamSRCDefault   = 0x08000000 // AUDCLNT_STREAMFLAGS_SRC_DEFAULT_QUALITY
	waveFormatPCM      = 1
	waveFormatFloat    = 3
	vtLPWSTR           = 31
	bufferDuration     = time.Second
	idleStop           = time.Second
	errDeviceNotFound  = 0x80070490 // E_NOTFOUND: no output device
	errDeviceGone      = 0x88890004 // AUDCLNT_E_DEVICE_INVALIDATED
	writeRetryInterval = 5 * time.Millisecond
)

// propertyKey is a PROPERTYKEY: the GUID itself, then the property.
type propertyKey struct {
	fmtid ole.GUID
	pid   uint32
}

// propVariant is a PROPVARIANT as 64-bit Windows lays it out.
type propVariant struct {
	vt       uint16
	reserved [3]uint16
	val      *uint16 // VT_LPWSTR, the only kind read
	pad      uintptr
}

type waveFormatEx struct {
	formatTag      uint16
	channels       uint16
	samplesPerSec  uint32
	avgBytesPerSec uint32
	blockAlign     uint16
	bitsPerSample  uint16
	size           uint16
}

// call calls method slot of the COM object obj with args. An argument may
// be the address of a variable, which then stays in place until the call
// returns: on the stack, which moves as it grows, Windows could write
// where the variable no longer is.
//
//go:uintptrescapes
func call(obj *ole.IUnknown, slot int, args ...uintptr) error {
	vt := (*[64]uintptr)(unsafe.Pointer(obj.RawVTable))
	hr, _, _ := syscall.SyscallN(vt[slot], append([]uintptr{uintptr(unsafe.Pointer(obj))}, args...)...)
	if hr != 0 {
		return ole.NewError(hr)
	}
	return nil
}

// callObject is call for a method whose last argument receives an object.
func callObject(obj *ole.IUnknown, slot int, args ...uintptr) (*ole.IUnknown, error) {
	var out *ole.IUnknown
	// The address is an argument of its own, so that out stays in place.
	err := callTo(obj, slot, args, uintptr(unsafe.Pointer(&out)))
	return out, err
}

//go:uintptrescapes
func callTo(obj *ole.IUnknown, slot int, args []uintptr, out uintptr) error {
	return call(obj, slot, append(args, out)...)
}

// wasapiOut plays chunks to an output device in shared mode, one stream per
// format, as a player opens a new stream when the format changes. Windows
// converts the stream to the device's mix format and mixes it under this
// process's audio session: the Volume Mixer shows its slider, and process
// loopback, as spytify-tap records, captures it. A stream that gets no
// audio for idleStop once its buffer is played is stopped, as a paused
// player's is, and started again with the next chunk.
type wasapiOut struct {
	device     *ole.IUnknown // IMMDevice
	deviceName string

	mu      sync.Mutex
	client  *ole.IUnknown // IAudioClient
	render  *ole.IUnknown // IAudioRenderClient
	format  pcm.Format
	frames  uint32 // the stream's buffer, in frames
	running bool
	last    time.Time
	closed  chan struct{}
	idle    sync.WaitGroup
}

// openWASAPI opens the output whose name holds part, or the default one.
func openWASAPI(part string) (*wasapiOut, error) {
	enum, err := ole.CreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
	if err != nil {
		return nil, fmt.Errorf("audio devices: %w", err)
	}
	defer enum.Release()
	w := &wasapiOut{closed: make(chan struct{})}
	if part == "" {
		w.device, err = callObject(enum, 4, eRender, eConsole)
		if err != nil {
			if oe, ok := err.(*ole.OleError); ok && oe.Code() == errDeviceNotFound {
				return nil, fmt.Errorf("no output device: %w", err)
			}
			return nil, fmt.Errorf("the default output: %w", err)
		}
		w.deviceName = friendlyName(w.device)
	} else if w.device, w.deviceName, err = findOutput(enum, part); err != nil {
		return nil, err
	}
	w.idle.Add(1)
	go w.stopWhenIdle()
	return w, nil
}

// findOutput gives the first active output whose name holds part, whatever
// its case.
func findOutput(enum *ole.IUnknown, part string) (*ole.IUnknown, string, error) {
	list, err := callObject(enum, 3, eRender, deviceStateActive)
	if err != nil {
		return nil, "", fmt.Errorf("audio outputs: %w", err)
	}
	defer list.Release()
	var n uint32
	if err := call(list, 3, uintptr(unsafe.Pointer(&n))); err != nil {
		return nil, "", err
	}
	var names []string
	for i := range n {
		dev, err := callObject(list, 4, uintptr(i))
		if err != nil {
			return nil, "", err
		}
		name := friendlyName(dev)
		if strings.Contains(strings.ToLower(name), strings.ToLower(part)) {
			return dev, name, nil
		}
		names = append(names, name)
		dev.Release()
	}
	return nil, "", fmt.Errorf("no active output's name holds %q; there are: %s", part, strings.Join(names, "; "))
}

// friendlyName is the device's name as Windows shows it, "" when unknown.
func friendlyName(dev *ole.IUnknown) string {
	store, err := callObject(dev, 4, 0) // STGM_READ
	if err != nil {
		return ""
	}
	defer store.Release()
	var pv propVariant
	if err := call(store, 5, uintptr(unsafe.Pointer(&pkeyDeviceFriendlyName)), uintptr(unsafe.Pointer(&pv))); err != nil {
		return ""
	}
	defer procPropVariantClear.Call(uintptr(unsafe.Pointer(&pv)))
	if pv.vt != vtLPWSTR || pv.val == nil {
		return ""
	}
	return windows.UTF16PtrToString(pv.val)
}

// write plays c, waiting for room in the stream's buffer.
func (w *wasapiOut) write(ctx context.Context, c capture.Chunk) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.client == nil || c.Format != w.format {
		if err := w.openStream(c.Format); err != nil {
			return err
		}
	}
	fb := uint32(c.Format.FrameBytes())
	data := c.Data
	for len(data) > 0 {
		var padding uint32
		if err := call(w.client, 6, uintptr(unsafe.Pointer(&padding))); err != nil {
			return streamError("padding", err)
		}
		n := min(w.frames-padding, uint32(len(data))/fb)
		if n == 0 {
			if !w.running {
				// A full buffer that does not play: start it.
				if err := w.start(); err != nil {
					return err
				}
				continue
			}
			w.mu.Unlock()
			select {
			case <-ctx.Done():
				w.mu.Lock()
				return ctx.Err()
			case <-time.After(writeRetryInterval):
			}
			w.mu.Lock()
			if w.client == nil {
				return nil
			}
			continue
		}
		var buf *byte
		if err := call(w.render, 3, uintptr(n), uintptr(unsafe.Pointer(&buf))); err != nil {
			return streamError("buffer", err)
		}
		copy(unsafe.Slice(buf, n*fb), data[:n*fb])
		if err := call(w.render, 4, uintptr(n), 0); err != nil {
			return streamError("buffer", err)
		}
		data = data[n*fb:]
	}
	w.last = time.Now()
	if !w.running {
		return w.start()
	}
	return nil
}

func (w *wasapiOut) start() error {
	if err := call(w.client, 10); err != nil {
		return streamError("start", err)
	}
	w.running = true
	return nil
}

// openStream plays what the current stream holds to its end, then opens
// one in f.
func (w *wasapiOut) openStream(f pcm.Format) error {
	w.drainAndCloseStream()
	if f.Channels < 1 || f.Channels > 2 {
		return fmt.Errorf("%s: only mono and stereo are played", f)
	}
	wf := waveFormatEx{
		formatTag:     waveFormatPCM,
		channels:      uint16(f.Channels),
		samplesPerSec: uint32(f.Rate),
		blockAlign:    uint16(f.FrameBytes()),
		bitsPerSample: uint16(f.Sample.Bytes() * 8),
	}
	if f.Sample == pcm.F32LE {
		wf.formatTag = waveFormatFloat
	}
	wf.avgBytesPerSec = wf.samplesPerSec * uint32(wf.blockAlign)
	client, err := callObject(w.device, 3, uintptr(unsafe.Pointer(iidIAudioClient)), clsctxAll, 0)
	if err != nil {
		return streamError("open", err)
	}
	hns := uintptr(bufferDuration / 100)
	if err := call(client, 3, audclntShared, streamAutoConvert|streamSRCDefault, hns, 0, uintptr(unsafe.Pointer(&wf)), 0); err != nil {
		client.Release()
		return streamError(fmt.Sprintf("open in %s", f), err)
	}
	var frames uint32
	if err := call(client, 4, uintptr(unsafe.Pointer(&frames))); err != nil {
		client.Release()
		return streamError("buffer size", err)
	}
	render, err := callObject(client, 14, uintptr(unsafe.Pointer(iidIAudioRenderClient)))
	if err != nil {
		client.Release()
		return streamError("render", err)
	}
	w.client, w.render, w.format, w.frames, w.running = client, render, f, frames, false
	return nil
}

// drainAndCloseStream lets the stream play what it holds, then closes it.
func (w *wasapiOut) drainAndCloseStream() {
	if w.client == nil {
		return
	}
	if w.running {
		deadline := time.Now().Add(bufferDuration)
		for time.Now().Before(deadline) {
			var padding uint32
			if call(w.client, 6, uintptr(unsafe.Pointer(&padding))) != nil || padding == 0 {
				break
			}
			w.mu.Unlock()
			time.Sleep(writeRetryInterval)
			w.mu.Lock()
			if w.client == nil {
				return
			}
		}
		_ = call(w.client, 11)
	}
	w.render.Release()
	w.client.Release()
	w.client, w.render, w.running = nil, nil, false
}

// dropStream stops the stream and closes it at once, with what it holds
// unplayed, as an output that goes away takes its stream.
func (w *wasapiOut) dropStream() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.client == nil {
		return
	}
	if w.running {
		_ = call(w.client, 11)
	}
	w.render.Release()
	w.client.Release()
	w.client, w.render, w.running = nil, nil, false
}

// isOutput reports whether the active output whose name holds part is the
// one w plays to, and gives that output's name.
func (w *wasapiOut) isOutput(part string) (bool, string, error) {
	enum, err := ole.CreateInstance(clsidMMDeviceEnumerator, iidIMMDeviceEnumerator)
	if err != nil {
		return false, "", fmt.Errorf("audio devices: %w", err)
	}
	defer enum.Release()
	dev, name, err := findOutput(enum, part)
	if err != nil {
		return false, "", err
	}
	defer dev.Release()
	a, err := deviceID(dev)
	if err != nil {
		return false, name, err
	}
	b, err := deviceID(w.device)
	return err == nil && a == b, name, err
}

// deviceID is an output's endpoint id (IMMDevice::GetId).
func deviceID(dev *ole.IUnknown) (string, error) {
	var id *uint16
	if err := call(dev, 5, uintptr(unsafe.Pointer(&id))); err != nil {
		return "", fmt.Errorf("device id: %w", err)
	}
	defer ole.CoTaskMemFree(uintptr(unsafe.Pointer(id)))
	return windows.UTF16PtrToString(id), nil
}

// stopWhenIdle stops a stream that played all it was given and got
// nothing for idleStop, so its audio session goes inactive as a paused
// player's does.
func (w *wasapiOut) stopWhenIdle() {
	defer w.idle.Done()
	// Its own thread: the stream's calls are allowed from any thread of the
	// multithreaded apartment.
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-w.closed:
			return
		case <-tick.C:
		}
		w.mu.Lock()
		if w.client != nil && w.running && time.Since(w.last) > idleStop {
			var padding uint32
			if call(w.client, 6, uintptr(unsafe.Pointer(&padding))) == nil && padding == 0 {
				if call(w.client, 11) == nil {
					w.running = false
				}
			}
		}
		w.mu.Unlock()
	}
}

func (w *wasapiOut) close() {
	close(w.closed)
	w.idle.Wait()
	w.mu.Lock()
	defer w.mu.Unlock()
	w.drainAndCloseStream()
	w.device.Release()
}

// streamError names what failed; an output that went away says so.
func streamError(what string, err error) error {
	if oe, ok := err.(*ole.OleError); ok && oe.Code() == errDeviceGone {
		return fmt.Errorf("the output device went away (%s): %w", what, err)
	}
	return fmt.Errorf("audio %s: %w", what, err)
}
