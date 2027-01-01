package fake

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/spytify/spytify/internal/meta"
)

// replay is a media session capture played back: the reads the real
// player's session gave (debug.media_session_capture), at the same times of
// the timeline's audio, in place of the reports the fake player would tell.
type replay struct {
	// reads are the capture's reads, in order.
	reads []meta.SessionLine
	// from is the capture's time at the start of the timeline's audio.
	from time.Time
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
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for n := 1; sc.Scan(); n++ {
		var l meta.SessionLine
		if err := json.Unmarshal(sc.Bytes(), &l); err != nil {
			return nil, fmt.Errorf("%s:%d: %w", path, n, err)
		}
		if l.Kind == meta.LineRead {
			r.reads = append(r.reads, l)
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
// audio is; nil before its first read, or when it had no session.
func (r *replay) at(t time.Time) *meta.SessionRead {
	want := r.from.Add(t.Sub(sessionEpoch))
	i := sort.Search(len(r.reads), func(i int) bool { return r.reads[i].At.After(want) })
	if i == 0 {
		return nil
	}
	read := r.reads[i-1].Read()
	if read != nil && !read.Updated.IsZero() {
		read.Updated = sessionEpoch.Add(read.Updated.Sub(r.from))
	}
	return read
}
