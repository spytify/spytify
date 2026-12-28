package pcm

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var errBroken = errors.New("the share dropped")

// breakingFile is a file whose handle breaks once broken is set, as a
// share that dropped or a drive that was dismounted breaks it: a write
// then puts land bytes in the file, says it wrote said, and fails.
type breakingFile struct {
	*os.File
	broken     bool
	land, said int
}

func (f *breakingFile) Write(b []byte) (int, error) {
	if !f.broken {
		return f.File.Write(b)
	}
	if n := min(f.land, len(b)); n > 0 {
		if _, err := f.File.Write(b[:n]); err != nil {
			return 0, err
		}
	}
	return min(f.said, len(b)), errBroken
}

// A WAV whose handle broke goes on in its file opened again: the file
// holds every frame, those it took before the break, those its failed
// write held, and those after. A failed write may have put part of itself
// in the file, said or not.
func TestAWAVGoesOnInItsFileOpenedAgain(t *testing.T) {
	f := Format{Rate: 44100, Channels: 2, Sample: S16LE}
	src := Synth{Seed: 1, FadeInMs: 30}.Render(f, f.FramesFromMs(20000))
	chunk := int(f.FramesFromMs(10)) * f.FrameBytes()
	for _, c := range []struct {
		name       string
		land, said int
		atClose    bool
	}{
		{"nothing-lands", 0, 0, false},
		{"part-lands-said", 1000, 1000, false},
		{"part-lands-unsaid", 1000, 0, false},
		{"at-close", 0, 0, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "take.wav")
			file, err := os.Create(path)
			if err != nil {
				t.Fatal(err)
			}
			bf := &breakingFile{File: file, land: c.land, said: c.said}
			w, err := NewWAV(bf, f)
			if err != nil {
				t.Fatal(err)
			}
			// 8 s before the break: one write of 1 MiB reached the file.
			at := int(f.FramesFromMs(8000)) * f.FrameBytes()
			for i := 0; i < at; i += chunk {
				if _, err := w.Write(src[i : i+chunk]); err != nil {
					t.Fatalf("write before the break: %v", err)
				}
			}
			bf.broken = true
			end := len(src)
			if c.atClose {
				end = at
				if err := w.Close(); !errors.Is(err, errBroken) {
					t.Fatalf("Close = %v on a broken handle", err)
				}
			} else {
				failed := false
				for !failed && at < len(src) {
					_, err := w.Write(src[at : at+chunk])
					at += chunk
					if err != nil {
						if !errors.Is(err, errBroken) {
							t.Fatal(err)
						}
						failed = true
					}
				}
				if !failed {
					t.Fatal("no write failed")
				}
			}
			again, err := os.OpenFile(path, os.O_WRONLY, 0)
			if err != nil {
				t.Fatal(err)
			}
			if err := w.Reopen(again); err != nil {
				t.Fatalf("Reopen: %v", err)
			}
			if !c.atClose {
				for ; at < len(src); at += chunk {
					if _, err := w.Write(src[at : at+chunk]); err != nil {
						t.Fatalf("write after Reopen: %v", err)
					}
				}
			}
			if err := w.Close(); err != nil {
				t.Fatalf("Close: %v", err)
			}
			got, data, err := ReadWAV(path)
			if err != nil || got != f {
				t.Fatalf("ReadWAV: %v, %v", got, err)
			}
			if !bytes.Equal(data, src[:end]) {
				t.Errorf("the file holds %d bytes of audio, want the %d written", len(data), end)
			}
			if st, _ := os.Stat(path); st.Size() != int64(44+end) {
				t.Errorf("the file is %d bytes, want %d", st.Size(), 44+end)
			}
		})
	}
}

// A file that holds less than it took, as one whose share lost writes it
// had said were made, is refused: the writer keeps its old file.
func TestAWAVRefusesAFileThatLostWhatItTook(t *testing.T) {
	f := Format{Rate: 44100, Channels: 2, Sample: S16LE}
	src := Synth{Seed: 2}.Render(f, f.FramesFromMs(8000))
	path := filepath.Join(t.TempDir(), "take.wav")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	bf := &breakingFile{File: file}
	w, _ := NewWAV(bf, f)
	if _, err := w.Write(src); err != nil {
		t.Fatal(err)
	}
	bf.broken = true
	if err := os.Truncate(path, 100); err != nil {
		t.Fatal(err)
	}
	again, err := os.OpenFile(path, os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer again.Close()
	if err := w.Reopen(again); err == nil || !strings.Contains(err.Error(), "holds 100 bytes") {
		t.Fatalf("Reopen = %v, want a file that lost what it took", err)
	}
	if w.f != File(bf) {
		t.Error("the writer left its file")
	}
	w.Close()
}
