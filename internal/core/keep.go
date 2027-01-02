package core

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/spytify/spytify/internal/place"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/tag"
	"github.com/spytify/spytify/pkg/proto"
)

// keeper holds the audio of the last takes cut short, stopped, moved along
// their track bar or recorded in low quality, so that whoever saw one
// skipped can save it after all with track.keep. It holds as many as
// recorder.keepable_takes says, as long as the output folder's disk keeps
// the room the recording needs (place.MinFreeBytes): each take waits there
// as its temp WAV. A take lasts until it is the oldest and one of these
// runs short, from one session to the next, or until the recorder quits.
type keeper struct {
	emit   func(method string, payload any)
	values func() settings.Values
	log    *Logger

	mu sync.Mutex
	// takes are the takes held, the oldest first.
	takes []*finishJob
}

// hold keeps j's audio, skipped for why, then lets the oldest takes go as
// fit says; it tells whether it held j. ms is how long its file plays once
// kept. A nil keeper holds nothing. A file cover is read now: the session
// removes its covers as it ends, and the take may be kept after that.
func (k *keeper) hold(j finishJob, why proto.SkipReason, ms int64) bool {
	if k == nil || j.played <= 0 {
		return false
	}
	j.rejected = why
	if strings.HasPrefix(j.info.ArtURL, "file://") {
		j.cover, j.coverMIME, _ = tag.FetchCover(context.Background(), nil, j.info.ArtURL)
	}
	k.mu.Lock()
	k.takes = append(k.takes, &j)
	k.mu.Unlock()
	k.emit(proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: j.id, Keepable: true, RecordedMs: ms})
	k.fit()
	return true
}

// fit lets the oldest takes go, one at a time, while more are held than
// recorder.keepable_takes, or while the output folder's disk has less
// free than the recording needs; each one let go gives its file's room
// back. The log says why each went.
func (k *keeper) fit() {
	if k == nil {
		return
	}
	v := k.values()
	for {
		k.mu.Lock()
		var why string
		if n := len(k.takes); n > int(v.Int(settings.RecorderKeepableTakes)) {
			why = fmt.Sprintf("%d takes held, over recorder.keepable_takes", n)
		} else if n > 0 {
			if free, ok := diskFree(v.Path(settings.OutputDir)); ok && free < place.MinFreeBytes {
				why = fmt.Sprintf("only %d MB free on the output folder's disk, under the %d MB the recording needs", free/1e6, int64(place.MinFreeBytes)/1e6)
			}
		}
		if why == "" {
			k.mu.Unlock()
			return
		}
		old := k.takes[0]
		k.takes = slices.Delete(k.takes, 0, 1)
		k.mu.Unlock()
		k.log.Infof("%q can no longer be kept: %s", old.info.Title, why)
		k.release(old)
	}
}

// drop lets every held take go.
func (k *keeper) drop() {
	if k == nil {
		return
	}
	k.mu.Lock()
	gone := k.takes
	k.takes = nil
	k.mu.Unlock()
	for _, old := range gone {
		k.release(old)
	}
}

func (k *keeper) release(j *finishJob) {
	_ = os.Remove(j.tmp)
	k.emit(proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: j.id})
}

// claim hands a held take over to be saved: the one named id, or the last
// one held when id is empty.
func (k *keeper) claim(id string) (finishJob, bool) {
	k.mu.Lock()
	i := len(k.takes) - 1
	if id != "" {
		i = slices.IndexFunc(k.takes, func(j *finishJob) bool { return j.id == id })
	}
	if i < 0 {
		k.mu.Unlock()
		return finishJob{}, false
	}
	j := k.takes[i]
	k.takes = slices.Delete(k.takes, i, i+1)
	k.mu.Unlock()
	k.emit(proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: j.id})
	return *j, true
}
