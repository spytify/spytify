package core

import (
	"context"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/tag"
	"github.com/spytify/spytify/pkg/proto"
)

// keeper holds the audio of the last takes cut short, stopped, moved along
// their track bar or recorded in low quality, as many as
// recorder.keepable_takes says, so that whoever saw one skipped can save it
// after all with track.keep. A take lasts until that many newer ones are
// held, from one session to the next, or until the recorder quits.
type keeper struct {
	emit   func(method string, payload any)
	values func() settings.Values

	mu sync.Mutex
	// takes are the takes held, the oldest first.
	takes []*finishJob
}

// hold keeps j's audio, skipped for why, and lets the oldest take go once
// more than recorder.keepable_takes are held; it tells whether it did. ms
// is how long its file plays once kept. A nil keeper holds nothing. A file
// cover is read now: the session removes its covers as it ends, and the
// take may be kept after that.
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
	var gone []*finishJob
	if n := len(k.takes) - int(k.values().Int(settings.RecorderKeepableTakes)); n > 0 {
		gone = slices.Clone(k.takes[:n])
		k.takes = slices.Delete(k.takes, 0, n)
	}
	k.mu.Unlock()
	for _, old := range gone {
		k.release(old)
	}
	k.emit(proto.EventTrackKeepable, proto.TrackKeepableEvent{ID: j.id, Keepable: true, RecordedMs: ms})
	return true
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
