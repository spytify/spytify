package fake

import (
	"bufio"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

// replay is a media session capture played back: the reads the real
// player's session gave (debug.media_session_capture), at the same times of
// the timeline's audio, in place of the reports the fake player would tell.
type replay struct {
	// reads are the capture's reads, in order.
	reads []replayRead
	// from is the capture's time at the start of the timeline's audio.
	from time.Time
}

// replayRead is a read of the capture and the cover it showed: the file of
// the capture's last cover of its title by then, "" for none.
type replayRead struct {
	meta.SessionLine
	cover string
}

// loadReplay reads the capture at path; fromMs is the time after its first
// read that starts the timeline's audio.
func loadReplay(path string, fromMs int64) (*replay, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := &replay{}
	// The last cover of each title, and the last read of each title.
	covers, last := map[string]string{}, map[string]int{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		var l meta.SessionLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		switch {
		case l.Kind == meta.LineRead:
			rr := replayRead{SessionLine: l}
			if l.HasCover {
				rr.cover = covers[l.Title]
			}
			last[l.Title] = len(r.reads)
			r.reads = append(r.reads, rr)
		case l.Kind == meta.LineCover && l.File != "":
			file := filepath.Join(filepath.Dir(path), filepath.FromSlash(l.File))
			if _, err := os.Stat(file); err != nil {
				// A timeline's capture names the covers it has.
				return nil, fmt.Errorf("%s:%d: %w", path, n, err)
			}
			covers[l.Title] = file
			// A cover is written after the read that showed it first.
			if i, ok := last[l.Title]; ok && r.reads[i].HasCover {
				r.reads[i].cover = file
			}
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if len(r.reads) == 0 {
		return nil, fmt.Errorf("%s has no read of the media session", path)
	}
	sort.SliceStable(r.reads, func(i, j int) bool { return r.reads[i].At.Before(r.reads[j].At) })
	r.from = r.reads[0].At.Add(ms(fromMs))
	return r, nil
}

// at is what a read of the session gives at t, a time of the stream: the
// capture's last read by then, its dates moved to the stream's as the
// audio is, with the cover it showed; nil before its first read, or when it
// had no session.
func (r *replay) at(t time.Time) *meta.SessionRead {
	want := r.from.Add(t.Sub(sessionEpoch))
	i := sort.Search(len(r.reads), func(i int) bool { return r.reads[i].At.After(want) })
	if i == 0 {
		return nil
	}
	rr := r.reads[i-1]
	read := rr.Read()
	if read != nil && !read.Updated.IsZero() {
		read.Updated = sessionEpoch.Add(read.Updated.Sub(r.from))
	}
	if read != nil && rr.cover != "" {
		read.Thumbnail = func() ([]byte, error) { return os.ReadFile(rr.cover) }
	}
	return read
}

// next is the stream's time of the read that followed t, as the poller the
// capture came from read, every so often: the recorder sees each read when
// that poller did, not up to one read later. The capture writes a read only
// when it changed, so the reads between two of its lines are spread evenly
// between them; after its last, they come every so often.
func (r *replay) next(t time.Time, every time.Duration) time.Time {
	want := r.from.Add(t.Sub(sessionEpoch))
	i := sort.Search(len(r.reads), func(i int) bool { return r.reads[i].At.After(want) })
	switch i {
	case 0:
		return t.Add(r.reads[0].At.Sub(want))
	case len(r.reads):
		return t.Add(every)
	}
	a, b := r.reads[i-1].At, r.reads[i].At
	n := max(1, time.Duration(math.Round(float64(b.Sub(a))/float64(every))))
	step := b.Sub(a) / n
	k := want.Sub(a)/step + 1
	next := b
	if k < n {
		next = a.Add(k * step)
	}
	return t.Add(next.Sub(want))
}
