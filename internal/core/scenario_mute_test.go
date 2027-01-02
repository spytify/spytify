package core

import (
	"regexp"
	"testing"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/pkg/proto"
)

// With Mute ads on, an ad is muted as soon as the player names it, not once
// its cut's search window has played (#1135). The timeline plays back the
// real player's media session on Windows from 17:56 to 18:39 on 2027-01-01,
// with its four ad breaks (debug.media_session_capture,
// internal/tools/sessiontimeline) and its tracks' titles, artists and
// albums made up, and the silence the recorder measured at the start of
// five tracks (lead_ms, from its log's cut windows). There, main muted the
// breaks' ads 570, 20, 30 and 670 ms after the player named them, when
// their windows closed; here main mutes them 370, 210, 440 and 740 ms
// after, as that recorder read the session with a phase of its own.
// Each mute is lifted, and each track saved. The files are not compared:
// the capture holds no silence between a track and the ad after it, so a
// cut there falls in the ad's audio, on main as with this change.
func TestAnAdIsMutedAsThePlayerNamesIt(t *testing.T) {
	tl := loadTimeline(t, "ads-muted-late")
	s := newScenario(t, tl, nil)
	s.run(t, tl)
	reason := map[int]string{}
	var skipped []fake.Expect
	files, breaks := 0, 0
	for _, e := range tl.Expect {
		reason[e.Item] = e.Reason
		if e.Saved {
			files++
			continue
		}
		skipped = append(skipped, e)
		if e.Reason == string(proto.SkipAd) && reason[e.Item-1] != e.Reason {
			breaks++
		}
	}
	for _, p := range fake.Verify(tl, skipped, files, s.out, s.events.all()) {
		t.Error(p)
	}
	on, off := 0, 0
	for _, m := range muteLine.FindAllStringSubmatch(s.logs.String(), -1) {
		if m[1] == "off" {
			off++
			continue
		}
		on++
		if m[3] != "0" {
			t.Errorf("ad break %d was muted %s ms after the player named its ad, %s ms into its audio; want as it was named", on, m[3], m[2])
		}
	}
	if on != breaks || off != on {
		t.Errorf("the player was muted %d times and unmuted %d times, for %d ad breaks", on, off, breaks)
	}
	if t.Failed() {
		t.Logf("log:\n%s", s.logs)
	}
}

var muteLine = regexp.MustCompile(`mute ads: (on|off), (-?\d+) ms into the item's audio, (-?\d+) ms after the player named it`)
