package ui

import (
	"bytes"
	"context"
	"image"
	"image/color"
	_ "image/jpeg"
	_ "image/png"
	"sync"
	"time"

	"golang.org/x/image/draw"

	"github.com/spytify/spytify/internal/tag"
)

// The sides of a cover in a list row and on the live card.
const (
	rowCover  = 40
	liveCover = 120
)

// thumbs is a cover at the sizes the app shows it, twice those in points
// for HiDPI screens: a cover can be thousands of pixels wide, and Fyne
// decodes and scales a picture from a resource again on every refresh, as
// a list row's is each time the list redraws. glow is the live card's
// background. All are nil while there is no cover.
type thumbs struct{ row, live, glow image.Image }

func newThumbs(data []byte) (thumbs, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return thumbs{}, err
	}
	live := shrink(img, 2*liveCover)
	return thumbs{row: shrink(live, 2*rowCover), live: live, glow: glow(live)}, nil
}

// newRowThumbs is a cover at a list row's size alone, as the Library shows
// it: the same picture as newThumbs's row, without the live card's two,
// which weigh ten times more.
func newRowThumbs(data []byte) (thumbs, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return thumbs{}, err
	}
	return thumbs{row: shrink(shrink(img, 2*liveCover), 2*rowCover)}, nil
}

// glowSide is the side, in pixels, of the cover behind the live card:
// stretched over the card with smooth scaling, so few pixels blur into the
// cover's colours. The graphics card stretches it; nothing is computed
// again per frame.
const glowSide = 6

// glow is a cover shrunk to a few pixels and darkened, so white text reads
// on it.
func glow(cover image.Image) image.Image {
	dst := image.NewNRGBA(image.Rect(0, 0, glowSide, glowSide))
	draw.BiLinear.Scale(dst, dst.Bounds(), cover, cover.Bounds(), draw.Src, nil)
	for i := 0; i < len(dst.Pix); i += 4 {
		for c := i; c < i+3; c++ {
			dst.Pix[c] = uint8(int(dst.Pix[c]) * 55 / 100)
		}
		dst.Pix[i+3] = 0xff
	}
	return dst
}

// noCoverGlow is the live card's background while its track has no cover:
// the app's green, deeper to the right.
var noCoverGlow = func() image.Image {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 0x1d, G: 0x7a, B: 0x45, A: 0xff})
	img.SetNRGBA(1, 0, color.NRGBA{R: 0x0f, G: 0x47, B: 0x29, A: 0xff})
	img.SetNRGBA(0, 1, color.NRGBA{R: 0x13, G: 0x5a, B: 0x33, A: 0xff})
	img.SetNRGBA(1, 1, color.NRGBA{R: 0x0b, G: 0x2e, B: 0x1c, A: 0xff})
	return img
}()

// shrink scales img down to fit in a square of side px, keeping its shape;
// a smaller picture stays as it is.
func shrink(img image.Image, px int) image.Image {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= px && h <= px {
		return img
	}
	if w >= h {
		w, h = px, max(1, h*px/w)
	} else {
		w, h = max(1, w*px/h), px
	}
	dst := image.NewNRGBA(image.Rect(0, 0, w, h))
	draw.CatmullRom.Scale(dst, dst.Bounds(), img, b, draw.Over, nil)
	return dst
}

// maxCovers is how many covers the cache keeps, the ones used last: the rows
// of a screen and a few on each side, about 10 MB of thumbnails. A row
// scrolled back to loads its cover again, from the file or the copy the
// Record list keeps.
const maxCovers = 60

// maxRowCovers is how many covers the Library keeps, the ones used last: at
// a row's size alone, about 26 KB each, 2.6 MB at most, a few screens of
// rows. A row scrolled back to within them shows its cover without reading
// its file again; further back, ffmpeg reads it again.
const maxRowCovers = 100

// covers loads album art once per URL, off the toolkit's goroutine, and
// keeps the thumbnails of the covers used last.
type covers struct {
	mu      sync.Mutex
	cache   map[string]thumbs
	used    map[string]uint64
	tick    uint64
	done    int
	pending map[string]bool
	loaded  func()
	// slots bounds the loads running at once.
	slots chan struct{}
	// max is how many covers the cache keeps: maxCovers, fewer in tests.
	max int
	// thumbs makes the sizes the screen shows: newThumbs, or newRowThumbs
	// for a screen that only has rows.
	thumbs func([]byte) (thumbs, error)
	// copies are the Record list's covers, kept in the output folder.
	copies *coverCopies
}

func newCovers(loaded func()) *covers {
	return &covers{cache: map[string]thumbs{}, used: map[string]uint64{}, pending: map[string]bool{}, loaded: loaded, slots: make(chan struct{}, 2), max: maxCovers,
		thumbs: newThumbs, copies: newCoverCopies(loaded)}
}

// newRowCovers keeps covers at a row's size alone, maxRowCovers of them.
func newRowCovers(loaded func()) *covers {
	c := newCovers(loaded)
	c.thumbs, c.max = newRowThumbs, maxRowCovers
	return c
}

// loads is how many covers finished loading, failed ones included, and
// copies made, found or looked for in vain: a screen that changed nothing
// else redraws its rows when it grows.
func (c *covers) loads() int {
	c.mu.Lock()
	done := c.done
	c.mu.Unlock()
	c.copies.mu.Lock()
	defer c.copies.mu.Unlock()
	return done + c.copies.done
}

// get returns the cover at url, none while it loads or when it failed.
func (c *covers) get(url string) thumbs {
	if url == "" {
		return thumbs{}
	}
	return c.load(url, func(ctx context.Context) ([]byte, error) {
		data, _, err := tag.FetchCover(ctx, nil, url)
		return data, err
	})
}

// load returns the cover cached under key, or starts fetch and returns none
// until it is done; loaded runs then, so the screen can draw it. The
// picture is decoded and shrunk there, once.
func (c *covers) load(key string, fetch func(context.Context) ([]byte, error)) thumbs {
	c.mu.Lock()
	defer c.mu.Unlock()
	if t, ok := c.cache[key]; ok {
		c.tick++
		c.used[key] = c.tick
		return t
	}
	if !c.pending[key] {
		c.pending[key] = true
		go func() {
			c.slots <- struct{}{}
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			data, err := fetch(ctx)
			cancel()
			var t thumbs
			if err == nil {
				t, _ = c.thumbs(data)
			}
			<-c.slots
			c.mu.Lock()
			delete(c.pending, key)
			c.put(key, t)
			c.done++
			c.mu.Unlock()
			if c.loaded != nil {
				c.loaded()
			}
		}()
	}
	return thumbs{}
}

// put caches t under key, in place of the cover used longest ago when the
// cache is full. c.mu is held.
func (c *covers) put(key string, t thumbs) {
	if _, ok := c.cache[key]; !ok && len(c.cache) >= c.max {
		oldest := ""
		for k, u := range c.used {
			if oldest == "" || u < c.used[oldest] {
				oldest = k
			}
		}
		delete(c.cache, oldest)
		delete(c.used, oldest)
	}
	c.tick++
	c.cache[key], c.used[key] = t, c.tick
}
