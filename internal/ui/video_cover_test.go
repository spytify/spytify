package ui

import (
	"image"
	_ "image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/pkg/proto"
)

// In its video mode, the player's cover is a frame of the video in a
// square, letterboxed or squeezed (#1131), as testdata/timelines/video.json
// plays it: the card shows it as it came, square, with its black bands
// where the frame has them.
func TestTheCardShowsAVideosFrameAsItCame(t *testing.T) {
	for _, name := range []string{"video-letterboxed.png", "video-squeezed.png"} {
		t.Run(name, func(t *testing.T) {
			path, err := filepath.Abs(filepath.Join("..", "..", "testdata", "timelines", name))
			if err != nil {
				t.Fatal(err)
			}
			f, err := os.Open(path)
			if err != nil {
				t.Fatal(err)
			}
			frame, _, err := image.Decode(f)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
			a, m, _ := newTestApp(t, filepath.Join(t.TempDir(), "absent.sock"))
			m.SetConn(model.Connected, "")
			m.SetInfo(info())
			m.SetSettings(defaults())
			m.Apply(event(t, proto.EventSessionState, proto.SessionStateEvent{State: proto.StateRecording}))
			url := fileURL(path)
			m.Apply(event(t, proto.EventTrackStarted, proto.TrackStartedEvent{Track: proto.Track{
				ID: "s-001", Artist: "Neon Harbor", Title: "Video", LengthMs: 18000, CoverURL: url}}))
			r := a.screens[tabRecord].(*recordScreen)
			eventually(t, "the card never showed the cover", func() bool {
				a.render()
				live := a.covers.get(url).live
				return live != nil && r.cover.Image == live
			})
			shown := r.cover.Image
			if b := shown.Bounds(); b.Dx() != 2*liveCover || b.Dy() != 2*liveCover {
				t.Fatalf("the card's cover is %v, want a square of %d", b, 2*liveCover)
			}
			got, want := blackBands(shown), blackBands(frame)
			for i := range want {
				// Shrunk from 300 to 240, a band's edge blurs by a row.
				if w := want[i] * shown.Bounds().Dx() / frame.Bounds().Dx(); got[i] < w-1 || got[i] > w+1 {
					t.Errorf("the card's black bands (top, bottom, left, right) are %v, want %v of %v", got, want, frame.Bounds().Size())
					break
				}
			}
		})
	}
}

// blackBands counts the rows at the top and bottom of img, and the columns
// at its left and right, that are black from one side to the other.
func blackBands(img image.Image) [4]int {
	b := img.Bounds()
	black := func(x, y int) bool {
		r, g, bl, _ := img.At(x, y).RGBA()
		return r < 0x1800 && g < 0x1800 && bl < 0x1800
	}
	row := func(y int) bool {
		for x := b.Min.X; x < b.Max.X; x++ {
			if !black(x, y) {
				return false
			}
		}
		return true
	}
	col := func(x int) bool {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			if !black(x, y) {
				return false
			}
		}
		return true
	}
	var n [4]int
	for y := b.Min.Y; y < b.Max.Y && row(y); y++ {
		n[0]++
	}
	for y := b.Max.Y - 1; y >= b.Min.Y+n[0] && row(y); y-- {
		n[1]++
	}
	for x := b.Min.X; x < b.Max.X && col(x); x++ {
		n[2]++
	}
	for x := b.Max.X - 1; x >= b.Min.X+n[2] && col(x); x-- {
		n[3]++
	}
	return n
}
