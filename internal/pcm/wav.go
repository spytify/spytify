package pcm

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

const (
	wavPCM   = 1
	wavFloat = 3
)

// WAVWriter streams PCM to a WAV file and fixes the header sizes on Close.
// It holds up to wavBuffer bytes before it writes them. What a failed
// write did not put in the file stays held, for the same file opened
// again (Reopen).
type WAVWriter struct {
	f      File
	buf    []byte
	format Format
	frames int64
	// put is how many bytes the file took, its header's included.
	put int64
}

const wavBuffer = 1 << 20

// File is what a WAVWriter writes to: an *os.File, or, in tests, one whose
// writes fail as a full disk's do.
type File interface {
	io.WriteSeeker
	io.Closer
	Name() string
}

// CreateWAV creates path and writes a header for format.
func CreateWAV(path string, format Format) (*WAVWriter, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	return NewWAV(f, format)
}

// NewWAV starts a WAV of format in f, which the writer then owns. Its
// header is written with the first frames.
func NewWAV(f File, format Format) (*WAVWriter, error) {
	w := &WAVWriter{f: f, buf: make([]byte, 0, wavBuffer), format: format}
	w.buf = append(w.buf, w.header(0)...)
	return w, nil
}

func (w *WAVWriter) header(dataBytes uint32) []byte {
	tag := uint16(wavPCM)
	if w.format.Sample == F32LE {
		tag = wavFloat
	}
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], 36+dataBytes)
	copy(h[8:], "WAVE")
	copy(h[12:], "fmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], tag)
	binary.LittleEndian.PutUint16(h[22:], uint16(w.format.Channels))
	binary.LittleEndian.PutUint32(h[24:], uint32(w.format.Rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(w.format.Rate*w.format.FrameBytes()))
	binary.LittleEndian.PutUint16(h[32:], uint16(w.format.FrameBytes()))
	binary.LittleEndian.PutUint16(h[34:], uint16(w.format.Sample.Bytes()*8))
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], dataBytes)
	return h
}

// Write appends whole frames. The frames are the writer's even when the
// file refuses them: they stay held for Reopen.
func (w *WAVWriter) Write(b []byte) (int, error) {
	if len(b)%w.format.FrameBytes() != 0 {
		return 0, fmt.Errorf("pcm: write of %d bytes is not a whole number of %d-byte frames", len(b), w.format.FrameBytes())
	}
	w.frames += int64(len(b) / w.format.FrameBytes())
	if len(w.buf)+len(b) <= cap(w.buf) {
		w.buf = append(w.buf, b...)
		return len(b), nil
	}
	if err := w.flush(); err != nil {
		w.buf = append(w.buf, b...)
		return len(b), err
	}
	if len(b) < cap(w.buf) {
		w.buf = append(w.buf, b...)
		return len(b), nil
	}
	n, err := w.f.Write(b)
	w.put += int64(n)
	if err == nil && n < len(b) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.buf = append(w.buf, b[n:]...)
	}
	return len(b), err
}

// flush writes what is held; what the file does not take stays held.
func (w *WAVWriter) flush() error {
	if len(w.buf) == 0 {
		return nil
	}
	n, err := w.f.Write(w.buf)
	w.put += int64(n)
	if err == nil && n < len(w.buf) {
		err = io.ErrShortWrite
	}
	w.buf = w.buf[:copy(w.buf, w.buf[n:])]
	return err
}

// Path is the file being written.
func (w *WAVWriter) Path() string { return w.f.Name() }

// Close flushes and patches the RIFF and data sizes. After a failed Close,
// Reopen and Close again finish the same file.
func (w *WAVWriter) Close() error {
	if err := w.flush(); err != nil {
		w.f.Close()
		return err
	}
	data := uint32(w.frames * int64(w.format.FrameBytes()))
	if _, err := w.f.Seek(0, io.SeekStart); err != nil {
		w.f.Close()
		return err
	}
	if _, err := w.f.Write(w.header(data)); err != nil {
		w.f.Close()
		return err
	}
	return w.f.Close()
}

// Reopen goes on in f, the writer's file opened again once its handle
// broke, as a share that dropped or a drive that was dismounted leaves it
// while the file itself is back: what the file took stays, and what it did
// not is written now. A file that holds less than it took is refused and
// closed, and the writer keeps its old one. Either way, f is the writer's.
func (w *WAVWriter) Reopen(f File) error {
	if err := w.resume(f); err != nil {
		f.Close()
		return err
	}
	_ = w.f.Close()
	w.f = f
	return w.flush()
}

// resume puts f where the writer stopped in it.
func (w *WAVWriter) resume(f File) error {
	end, err := f.Seek(0, io.SeekEnd)
	if err != nil {
		return err
	}
	if end < w.put {
		return fmt.Errorf("pcm: %s holds %d bytes of the %d written to it", f.Name(), end, w.put)
	}
	if t, ok := f.(interface{ Truncate(int64) error }); ok && end > w.put {
		// A write that failed may have left part of itself.
		if err := t.Truncate(w.put); err != nil {
			return err
		}
	}
	_, err = f.Seek(w.put, io.SeekStart)
	return err
}

// ReadWAV loads a 16-bit PCM or 32-bit float WAV file.
func ReadWAV(path string) (Format, []byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return Format{}, nil, err
	}
	defer f.Close()
	return DecodeWAV(bufio.NewReader(f))
}

// DecodeWAV parses a WAV stream.
func DecodeWAV(r io.Reader) (Format, []byte, error) {
	format, size, err := readWAVHeader(r)
	if err != nil {
		return Format{}, nil, err
	}
	if size == 0 || size == 0xFFFFFFFF {
		data, err := io.ReadAll(r)
		return format, data[:len(data)-len(data)%format.FrameBytes()], err
	}
	data := make([]byte, size)
	n, err := io.ReadFull(r, data)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return Format{}, nil, err
	}
	return format, data[:n-n%format.FrameBytes()], nil
}

// readWAVHeader reads up to the start of the data chunk and returns the
// format and the chunk's declared size (0 or 0xFFFFFFFF: unknown).
func readWAVHeader(r io.Reader) (Format, uint32, error) {
	var riff [12]byte
	if _, err := io.ReadFull(r, riff[:]); err != nil {
		return Format{}, 0, err
	}
	if string(riff[0:4]) != "RIFF" || string(riff[8:12]) != "WAVE" {
		return Format{}, 0, errors.New("pcm: not a WAV file")
	}
	var format Format
	haveFmt := false
	for {
		var hdr [8]byte
		if _, err := io.ReadFull(r, hdr[:]); err != nil {
			return Format{}, 0, fmt.Errorf("pcm: no data chunk: %w", err)
		}
		size := binary.LittleEndian.Uint32(hdr[4:])
		switch string(hdr[0:4]) {
		case "fmt ":
			// 16 bytes at least; a broken size must not panic nor allocate
			// gigabytes.
			if size < 16 || size > 1<<10 {
				return Format{}, 0, fmt.Errorf("pcm: fmt chunk of %d bytes", size)
			}
			body := make([]byte, size)
			if _, err := io.ReadFull(r, body); err != nil {
				return Format{}, 0, err
			}
			tag := binary.LittleEndian.Uint16(body[0:])
			if tag == 0xFFFE && size >= 26 {
				tag = binary.LittleEndian.Uint16(body[24:])
			}
			bits := binary.LittleEndian.Uint16(body[14:])
			format = Format{Rate: int(binary.LittleEndian.Uint32(body[4:])), Channels: int(binary.LittleEndian.Uint16(body[2:]))}
			switch {
			case tag == wavPCM && bits == 16:
				format.Sample = S16LE
			case tag == wavFloat && bits == 32:
				format.Sample = F32LE
			default:
				return Format{}, 0, fmt.Errorf("pcm: unsupported WAV encoding tag=%d bits=%d", tag, bits)
			}
			haveFmt = true
		case "data":
			if !haveFmt {
				return Format{}, 0, errors.New("pcm: data chunk before fmt chunk")
			}
			return format, size, nil
		default:
			if _, err := io.CopyN(io.Discard, r, int64(size+size%2)); err != nil {
				return Format{}, 0, err
			}
		}
	}
}

// WAVFile reads a WAV file's frames on demand, so a long one is never
// held whole in memory.
type WAVFile struct {
	f      *os.File
	format Format
	offset int64 // of the first frame
	frames int64
}

// OpenWAV opens a 16-bit PCM or 32-bit float WAV file for reading.
func OpenWAV(path string) (*WAVFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	format, size, err := readWAVHeader(f)
	if err != nil {
		f.Close()
		return nil, err
	}
	offset, err := f.Seek(0, io.SeekCurrent)
	if err != nil {
		f.Close()
		return nil, err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	bytes := st.Size() - offset
	if size != 0 && size != 0xFFFFFFFF && int64(size) < bytes {
		bytes = int64(size)
	}
	return &WAVFile{f: f, format: format, offset: offset, frames: bytes / int64(format.FrameBytes())}, nil
}

func (w *WAVFile) Format() Format { return w.format }

// Frames is the number of whole frames in the file.
func (w *WAVFile) Frames() int64 { return w.frames }

// ReadFrames returns frames [from, to), clamped to the file.
func (w *WAVFile) ReadFrames(from, to int64) ([]byte, error) {
	from, to = max(from, 0), min(to, w.frames)
	if to <= from {
		return nil, nil
	}
	fb := int64(w.format.FrameBytes())
	b := make([]byte, (to-from)*fb)
	_, err := w.f.ReadAt(b, w.offset+from*fb)
	return b, err
}

func (w *WAVFile) Close() error { return w.f.Close() }
