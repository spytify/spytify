package core

import (
	"fmt"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spytify/spytify/pkg/proto"
)

// The player gave an ad the next track's name, its length and position the
// ad's, and played it on to its end (#1132): 5 s in at 16:52, 250 ms after
// naming it at 17:02. The ad stays an ad under that name: the player stays
// muted through it and the next ad, and no take of it is saved, even
// partial with recorder.auto_save_partial.
func TestAnAdRenamedToTheNextTrackStaysAMutedAd(t *testing.T) {
	for _, name := range []string{"renamed-ad", "renamed-ad-at-its-start"} {
		t.Run(name, func(t *testing.T) {
			tl := loadTimeline(t, name)
			s := newScenario(t, tl, map[string]any{"recorder.mute_ads": true, "recorder.auto_save_partial": true})
			// Stream times: the first track, then the two ads, then the
			// last track, each after its gap.
			first, ad, next := tl.Items[0], tl.Items[1], tl.Items[2]
			adFrom := tl.LeadInMs + first.LengthMs + first.GapMs
			adsTo := adFrom + ad.LengthMs + ad.GapMs + next.LengthMs + next.GapMs
			volumeAt := map[int64]float64{}
			probe := func(ms int64) {
				s.player.At(ms, func() { volumeAt[ms], _ = s.player.Volume() })
			}
			// Muting comes about a second into the first ad, and goes
			// about a second into the last track.
			var muted []int64
			for ms := adFrom + 2000; ms <= adsTo-1000; ms += 500 {
				muted = append(muted, ms)
				probe(ms)
			}
			trackMs, lastMs := tl.LeadInMs+first.LengthMs/2, adsTo+5000
			probe(trackMs)
			probe(lastMs)
			runWith(t, s, SessionOptions{EndOnStop: true})
			var heard []string
			for _, ms := range muted {
				if v, ok := volumeAt[ms]; !ok || v != 0 {
					heard = append(heard, fmt.Sprintf("%.1f s: %v", float64(ms)/1000, v))
				}
			}
			if len(heard) > 0 {
				t.Errorf("the player was not muted during the ads: %s", strings.Join(heard, ", "))
			}
			if volumeAt[trackMs] != 1 || volumeAt[lastMs] != 1 {
				t.Errorf("volume during the tracks: %v, then %v, want 1", volumeAt[trackMs], volumeAt[lastMs])
			}
			if _, skipped := outcome(t, s); skipped[ad.Title] != proto.SkipAd {
				t.Errorf("the ad was skipped for %q, want ad", skipped[ad.Title])
			}
			_ = filepath.WalkDir(s.out, func(path string, d fs.DirEntry, err error) error {
				if err == nil && strings.Contains(d.Name(), "(partial)") {
					t.Errorf("a partial take was saved: %s", d.Name())
				}
				return nil
			})
			if t.Failed() {
				t.Logf("log:\n%s", s.logs)
			}
		})
	}
}
