package meta

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// pollScript runs inside osascript as JavaScript for Automation. It polls
// the player's scripting interface (current track, player state, player
// position, sound volume) and prints one JSON line per poll. The volume is
// read only with an item loaded: a player with none reports 0. Asking whether the player
// runs never launches it; nothing else is asked unless it runs.
const pollScript = `
ObjC.import('Foundation');
function out(o) {
  $.NSFileHandle.fileHandleWithStandardOutput.writeData($(JSON.stringify(o) + "\n").dataUsingEncoding($.NSUTF8StringEncoding));
}
function get(f) { try { return f(); } catch (e) { return null; } }
function track(p) {
  return {
    id: p.id === undefined || p.id === null ? null : String(p.id),
    name: p.name || "",
    artist: p.artist || "",
    album: p.album || "",
    albumArtist: p.albumArtist || "",
    duration: typeof p.duration === "number" ? p.duration : null,
    trackNumber: p.trackNumber || 0,
    discNumber: p.discNumber || 0,
    year: typeof p.year === "number" ? p.year : 0,
    artworkUrl: p.artworkUrl || "",
    url: p.url || ""
  };
}
// fields reads the track one property at a time, for players whose
// dictionary does not answer "properties" of the current track.
function fields(t) {
  const p = {};
  ["id", "name", "artist", "album", "albumArtist", "duration", "trackNumber", "discNumber", "year", "artworkUrl", "url"].forEach(function (k) {
    const v = get(() => t[k]());
    if (v !== null) { p[k] = v; }
  });
  return p;
}
function run(argv) {
  const spec = argv[0];
  const interval = parseFloat(argv[1] || "0.25");
  let app = null;
  let wholeRecord = true;
  let lastID = null, last = null;
  while (true) {
    // Application() throws while the player is not installed; try again.
    app = app || get(() => Application(spec));
    if (!app || !get(() => app.running())) { out({running: false}); delay(interval); continue; }
    let state = null, error = "";
    try { state = String(app.playerState()); } catch (e) { error = String(e); }
    let current = null;
    if (wholeRecord) {
      const props = get(() => app.currentTrack.properties());
      if (props) { current = track(props); } else { wholeRecord = false; }
    }
    if (!wholeRecord) {
      // One event per poll for the id; the rest only when it changes.
      const id = get(() => app.currentTrack.id());
      if (id === null) {
        lastID = null; last = null;
      } else if (String(id) !== lastID || !last) {
        last = track(fields(app.currentTrack));
        lastID = String(id);
      }
      current = last;
    }
    const volume = current ? get(() => app.soundVolume()) : null;
    out({running: true, state: state || "", position: get(() => app.playerPosition()), track: current, volume: volume, error: error});
    delay(interval);
  }
}
`

// controlScript runs one command against the player.
const controlScript = `
function run(argv) {
  const app = Application(argv[0]);
  if (!app.running()) { throw new Error("player not running"); }
  switch (argv[1]) {
    case "volume": {
      // A player with no item loaded says 0, whatever its volume: none is
      // known then.
      let loaded = false;
      try { loaded = app.currentTrack.id() !== null; } catch (e) {}
      return loaded ? String(app.soundVolume()) : "none";
    }
    case "restart": {
      // A player may echo the new position, then carry on where it was:
      // read it back twice, and try again. The result is where it is.
      let at = 0;
      for (let i = 0; i < 3; i++) {
        app.playerPosition = 0;
        delay(0.5);
        const soon = Number(app.playerPosition());
        delay(0.5);
        at = Number(app.playerPosition());
        if (soon < 2 && at < 3) { break; }
      }
      return String(at);
    }
    case "setvolume": app.soundVolume = parseInt(argv[2], 10); return "";
    case "playurl": app.playTrack(argv[2]); return "";
    default: app[argv[1]](); return "";
  }
}
`

// JXA reads now-playing from the player's AppleScript dictionary on macOS.
// Players that are scriptable expose the same vocabulary: current track,
// player state, player position, next track, pause, sound volume. The
// player is named by its bundle id (or process name), never in code.
type JXA struct {
	Interval time.Duration
	// Logf receives scripting errors, once per distinct message.
	Logf func(format string, args ...any)

	mu   sync.Mutex
	spec string
	unit string
	ask  restartAsk
}

// NewJXA returns a backend polling every 250 ms.
func NewJXA() *JXA { return &JXA{Interval: 250 * time.Millisecond} }

// Target sets the player for Control and Volume without watching it.
func (j *JXA) Target(t target.Target) {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.spec, j.unit = t.AppSpecifier(), t.DurationUnit
}

func (j *JXA) specifier() string {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.spec
}

type polledTrack struct {
	ID          *string  `json:"id"`
	Name        string   `json:"name"`
	Artist      string   `json:"artist"`
	Album       string   `json:"album"`
	AlbumArtist string   `json:"albumArtist"`
	Duration    *float64 `json:"duration"`
	TrackNumber int      `json:"trackNumber"`
	DiscNumber  int      `json:"discNumber"`
	Year        int      `json:"year"`
	ArtworkURL  string   `json:"artworkUrl"`
	URL         string   `json:"url"`
}

type playerPoll struct {
	Running  bool         `json:"running"`
	State    string       `json:"state"`
	Position *float64     `json:"position"`
	Track    *polledTrack `json:"track"`
	// Volume is the player's sound volume, from 0 to 100, or nil.
	Volume *float64 `json:"volume"`
	Error  string   `json:"error"`
	// at is when the poll was read; zero leaves seeks undetected.
	at time.Time
	// skip is a read that says nothing of the player, which the tracker
	// does not see.
	skip bool
	// noTimeline is a skipped read of a session with no timeline, which
	// the bug tracker hears of.
	noTimeline bool
	// app is the media session's app id, for a skipped read.
	app string
	// reported is when the player made the position report the poll
	// carries, and reportPos that report's position, for a player that
	// dates its reports (Windows' media session); zero otherwise. Its
	// title and its timeline (position and length) are updated apart, in
	// either order (#962, #963).
	reported  time.Time
	reportPos time.Duration
}

// explain turns a scripting error into what the user can do about it.
func explain(err string) string {
	if strings.Contains(err, "-1743") || strings.Contains(err, "Not authorized") || strings.Contains(err, "not allowed") {
		return "macOS does not let spytify read the player: allow it in System Settings > Privacy & Security > Automation (" + err + ")"
	}
	return "the player's AppleScript interface failed: " + err
}

// durationMs converts the dictionary's track length: some players report
// milliseconds (an integer), others seconds (a real).
func durationMs(d float64, unit string) int64 {
	switch unit {
	case "ms":
		return int64(math.Round(d))
	case "s":
		return int64(math.Round(d * 1000))
	}
	if d == math.Trunc(d) {
		return int64(d)
	}
	return int64(math.Round(d * 1000))
}

func (p playerPoll) info(unit string) TrackInfo {
	if p.Track == nil {
		return TrackInfo{}
	}
	t := p.Track
	info := TrackInfo{
		Title:       strings.TrimSpace(t.Name),
		Album:       strings.TrimSpace(t.Album),
		TrackNumber: t.TrackNumber,
		DiscNumber:  t.DiscNumber,
		Year:        t.Year,
		ArtURL:      t.ArtworkURL,
		URL:         t.URL,
	}
	if t.ID != nil {
		info.ID = *t.ID
	}
	if a := strings.TrimSpace(t.Artist); a != "" {
		info.Artists = []string{a}
	}
	if a := strings.TrimSpace(t.AlbumArtist); a != "" {
		info.AlbumArtists = []string{a}
	}
	if t.Duration != nil {
		info.LengthMs = durationMs(*t.Duration, unit)
	}
	// The Windows poller saves the cover to a temporary file.
	if !strings.HasPrefix(info.ArtURL, "http://") && !strings.HasPrefix(info.ArtURL, "https://") && !strings.HasPrefix(info.ArtURL, "file:///") {
		info.ArtURL = ""
	}
	return info
}

func (p playerPoll) status() Status {
	switch strings.ToLower(p.State) {
	case "playing", "fast forwarding", "rewinding":
		return Playing
	case "paused":
		return Paused
	}
	return Stopped
}

// pollTracker turns the stream of polls into change events.
type pollTracker struct {
	unit    string
	started bool
	running bool
	last    TrackInfo
	status  Status
	lastPos int64
	lastAt  time.Time
	// volume is the last volume reported, from 0 to 1, once known.
	volume      float64
	volumeKnown bool
	// ask is the backend's restart asked by Spytify, nil for none.
	ask *restartAsk
	// reported is the date of the last dated report seen.
	reported time.Time
	// ahead is since when a dated report has given the item a length of
	// another item at its start, the next item's timeline come before its
	// title; zero when not. aheadFrom is where the item stood then.
	ahead     time.Time
	aheadFrom int64
	// staleAt is the date of a report still about the last item when the
	// next one's title came first: its length is not the new item's.
	staleAt time.Time
	// lastReport is the date of the last fresh dated report, of the item
	// lastReportOf at lastReportPos: the next report of the same item is
	// measured against it, not against the wall clock and the status.
	lastReport    time.Time
	lastReportPos time.Duration
	lastReportOf  TrackInfo
	// fell is how far the last poll, playing, fell back near the item's
	// start, short of a restart from further on; 0 when it did not. The
	// next poll tells a restart, still playing, from a pause (#1008).
	fell int64
}

// sinceReport is how far a fresh dated report of info moved from the last
// one, and how much time passed between the two. ok is false when the last
// report was of another item, or there was none.
func (k *pollTracker) sinceReport(p playerPoll, info TrackInfo) (moved, elapsed time.Duration, ok bool) {
	if k.lastReport.IsZero() || info.Empty() || !equalInfo(info, k.lastReportOf) {
		return 0, 0, false
	}
	return p.reportPos - k.lastReportPos, p.reported.Sub(k.lastReport), true
}

// noteReport keeps p's dated report, of info, as the measure of the next.
func (k *pollTracker) noteReport(p playerPoll, info TrackInfo) {
	if !p.reported.IsZero() {
		k.lastReport, k.lastReportPos, k.lastReportOf = p.reported, p.reportPos, info
	}
}

// expected is where the player should be at p from the last poll: as far
// on as the clock went while it played. It is -1 when unknown.
func (k *pollTracker) expected(p playerPoll) int64 {
	if k.lastPos < 0 || p.at.IsZero() || k.lastAt.IsZero() {
		return -1
	}
	e := k.lastPos
	if k.status == Playing {
		e += p.at.Sub(k.lastAt).Milliseconds()
	}
	return e
}

// timelineAhead is a dated report of the next item's timeline come before
// its title: the last item's title, another length, from its start. The
// change waits for the title, up to titleWaitMs.
func (k *pollTracker) timelineAhead(p playerPoll, info TrackInfo, fresh bool) bool {
	if p.reported.IsZero() || info.Empty() || !sameItem(info, k.last) || info.LengthMs <= 0 || k.last.LengthMs <= 0 || info.LengthMs == k.last.LengthMs {
		k.ahead = time.Time{}
		return false
	}
	if k.ahead.IsZero() {
		if !fresh || p.reportPos >= restartToMs*time.Millisecond {
			return false
		}
		k.ahead, k.aheadFrom = p.at, k.lastPos
	}
	return true
}

// titleAhead is the next item's title come before its timeline: another
// title with the last item's length, at a position that goes on from the
// last item's.
func (k *pollTracker) titleAhead(info TrackInfo, pos, expected int64, dated bool) bool {
	if !dated || info.Empty() || k.last.Empty() || sameItem(info, k.last) || info.LengthMs <= 0 || info.LengthMs != k.last.LengthMs || expected < 0 || pos < restartToMs {
		return false
	}
	d := pos - expected
	return d <= seekSlackMs && d >= -seekSlackMs
}

// volumeChange is a VolumeChanged for a volume first known or changed.
func (k *pollTracker) volumeChange(p playerPoll) []Event {
	if p.Volume == nil || p.Track == nil {
		return nil
	}
	v := *p.Volume / 100
	if k.volumeKnown && v == k.volume {
		return nil
	}
	k.volume, k.volumeKnown = v, true
	return []Event{{Kind: VolumeChanged, Volume: v, PositionMs: -1}}
}

// A position that jumps back near zero on the same item is a restart.
const (
	restartFromMs = 3000
	// endResetMs: a player that reports 0:00 within this much of an item's
	// end is between two items, not starting this one over.
	endResetMs = 3000
	// seekSlackMs is how far the position may drift from the wall clock
	// between two polls before it counts as a seek.
	seekSlackMs = 2000
	restartToMs = 1500
	// repeatToMs: a dated report this near the start of the item that
	// was at its end, same title and length, is the item played again.
	// A player that reports every 4.5 s may first report the second play
	// that far in.
	repeatToMs = 5000
	// titleWaitMs is how long a timeline of another length may wait for
	// its title before it counts as the same title started over.
	titleWaitMs = 2000
)

func (k *pollTracker) next(p playerPoll) []Event {
	pos := int64(-1)
	if p.Position != nil {
		pos = int64(math.Round(*p.Position * 1000))
	}
	fell := k.fell
	k.fell = 0
	if !k.started {
		k.started = true
		k.running = p.Running
		if !p.Running {
			return []Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}
		}
		k.last, k.status, k.lastPos = p.info(k.unit), p.status(), pos
		k.noteReport(p, k.last)
		return append([]Event{{Kind: TrackChanged, Track: k.last, PositionMs: pos}, {Kind: StatusChanged, Status: k.status, PositionMs: pos}}, k.volumeChange(p)...)
	}
	if !p.Running {
		if k.running {
			k.running, k.last, k.status, k.volumeKnown = false, TrackInfo{}, Stopped, false
			return []Event{{Kind: PlayerGone, PositionMs: -1}}
		}
		return nil
	}
	var out []Event
	if !k.running {
		k.running = true
		out = append(out, Event{Kind: PlayerAppeared, PositionMs: -1})
	}
	info := p.info(k.unit)
	dated := !p.reported.IsZero()
	fresh := dated && !p.reported.Equal(k.reported)
	if dated {
		k.reported = p.reported
	}
	// The title came before its timeline: until the next report, the
	// length is the last item's, not this one's.
	if !k.staleAt.IsZero() {
		if dated && p.reported.Equal(k.staleAt) {
			info.LengthMs = 0
		} else {
			k.staleAt = time.Time{}
		}
	}
	if k.timelineAhead(p, info, fresh) {
		if p.at.Sub(k.ahead) >= titleWaitMs*time.Millisecond {
			// No other title came: the same title, at another length,
			// started over when it was further on, as any restart;
			// near its start, the player only told its length again.
			restart := k.aheadFrom > restartFromMs
			k.ahead, k.last = time.Time{}, info
			out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: restart})
		}
	} else if !equalInfo(info, k.last) {
		evPos := pos
		if k.titleAhead(info, pos, k.expected(p), dated) {
			k.staleAt, info.LengthMs, evPos = p.reported, 0, -1
		}
		k.last = info
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: evPos})
	} else if !info.Empty() && k.status == Playing && k.ask.made(p.at, pos, k.expected(p)) {
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if fresh && !info.Empty() && info.LengthMs > 0 && p.status() == Playing && p.reportPos < repeatToMs*time.Millisecond && k.lastPos >= info.LengthMs-endResetMs && k.lastPos-pos > restartBackMs {
		// A dated report back at the start of the item that was at its
		// end, same title and length, is that item played again: a
		// repeat, or the same song twice in a row. The next item comes
		// with its own title or length. Back is a fall: an item under
		// endResetMs+repeatToMs is near its end and its start at once
		// while it plays on.
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if !info.Empty() && pos >= 0 && pos < restartToMs && info.LengthMs > 0 && k.lastPos >= info.LengthMs-endResetMs {
		// The item ended; the next one's metadata follows.
	} else if !info.Empty() && pos >= 0 && pos < restartToMs && k.lastPos-pos > restartFromMs {
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if fell > 0 && !info.Empty() && p.status() == Playing && pos >= 0 && pos < restartToMs {
		// Still playing near its start a poll after it fell there: the
		// item started over, however little it had played.
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if !dated && !info.Empty() && pos >= 0 && pos < restartToMs && k.lastPos-pos > restartBackMs && (p.status() == Playing || pos == 0) {
		// A short fall back near the start, where every poll is the
		// player's own position. Playing, it may be a pause: the player's
		// position runs about 0.5 s ahead while it plays and falls back
		// as much when it pauses, even a poll before it says paused. So
		// the next poll decides. Paused, a restart sets the position to 0
		// itself. A pause lands there only at the very start of a track,
		// which a restart then takes whole.
		if p.status() == Playing {
			k.fell = k.lastPos - pos
		} else {
			out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
		}
	} else if fell > seekSlackMs && !info.Empty() {
		// The fall was paused at once: the track bar's, as a fall that
		// far always was.
		out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
	} else if dated {
		// A dated report is measured against the last one, not against
		// the wall clock: a player may tell its status up to 10 s late
		// and its position only every 4.5 s.
		if moved, elapsed, ok := k.sinceReport(p, info); fresh && ok {
			const slack = seekSlackMs * time.Millisecond
			switch d := moved - elapsed; {
			case p.reportPos < restartToMs*time.Millisecond && -moved > restartBackMs*time.Millisecond:
				// Back to its start, the item started over, however
				// little it had played: a track paused as it began
				// and played again from the start is recorded.
				out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
			case (d > slack || d < -slack) && (moved > slack || moved < -slack):
				// A playing item moves on as far as the time between
				// two reports, and a paused one stays put: any other
				// move is the track bar's.
				out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
			}
		}
	} else if expected := k.expected(p); !info.Empty() && pos >= 0 && expected >= 0 {
		if d := pos - expected; d > seekSlackMs || d < -seekSlackMs {
			out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
		}
	}
	if fresh {
		k.noteReport(p, info)
	}
	if pos >= 0 {
		k.lastPos, k.lastAt = pos, p.at
	}
	if st := p.status(); st != k.status {
		k.status = st
		out = append(out, Event{Kind: StatusChanged, Status: st, PositionMs: pos})
	}
	return append(out, k.volumeChange(p)...)
}

// Watch starts the poller and reports changes.
func (j *JXA) Watch(ctx context.Context, t target.Target) (<-chan Event, error) {
	j.Target(t)
	spec := j.specifier()
	if spec == "" {
		return nil, ErrNoPlayer
	}
	interval := j.Interval
	if interval <= 0 {
		interval = 250 * time.Millisecond
	}
	cmd := proc.CommandContext(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", pollScript, spec, strconv.FormatFloat(interval.Seconds(), 'f', 3, 64))
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, fmt.Errorf("osascript: %w", err)
	}
	out := make(chan Event, 64)
	tracker := &pollTracker{unit: t.DurationUnit, ask: &j.ask}
	go func() {
		defer cmd.Wait()
		sc := bufio.NewScanner(stdout)
		sc.Buffer(make([]byte, 1<<16), 1<<20)
		lastErr := ""
		for sc.Scan() {
			var p playerPoll
			if json.Unmarshal(sc.Bytes(), &p) != nil {
				continue
			}
			p.at = time.Now()
			if p.Error != lastErr {
				lastErr = p.Error
				if p.Error != "" && j.Logf != nil {
					j.Logf("now playing: %s", explain(p.Error))
				}
			}
			for _, e := range tracker.next(p) {
				select {
				case out <- e:
				case <-ctx.Done():
					return
				}
			}
		}
	}()
	return out, nil
}

func (j *JXA) run(args ...string) (string, error) {
	spec := j.specifier()
	if spec == "" {
		return "", ErrNoPlayer
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmdArgs := append([]string{"-l", "JavaScript", "-e", controlScript, spec}, args...)
	b, err := proc.CommandContext(ctx, "/usr/bin/osascript", cmdArgs...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(b))
		if strings.Contains(msg, "not running") || strings.Contains(msg, "(-2700)") || strings.Contains(msg, "can't be found") {
			return "", ErrNoPlayer
		}
		if strings.Contains(msg, "-1743") || strings.Contains(msg, "Not authorized") {
			return "", errors.New("macOS refused to let spytify control the player: allow it in System Settings > Privacy & Security > Automation")
		}
		return "", fmt.Errorf("%w: %s", ErrUnsupported, msg)
	}
	return strings.TrimSpace(string(b)), nil
}

// Control sends a transport command through the player's dictionary.
func (j *JXA) Control(cmd proto.PlayerCmd) error {
	method := map[proto.PlayerCmd]string{proto.CmdPlay: "play", proto.CmdPause: "pause", proto.CmdNext: "nextTrack", proto.CmdPrevious: "previousTrack", proto.CmdRestart: "restart"}[cmd]
	if method == "" {
		return ErrUnsupported
	}
	if cmd != proto.CmdRestart {
		_, err := j.run(method)
		return err
	}
	// Armed first: a poll may see the restart before the script returns.
	j.ask.arm(time.Now())
	out, err := j.run(method)
	if err == nil {
		err = restarted(out)
	}
	if err != nil {
		j.ask.disarm()
	}
	return err
}

// PlayURL plays a playlist or album link from its first track, through
// the dictionary's play track command; it takes the link the player
// copies as well as its URI.
func (j *JXA) PlayURL(url string) error {
	_, err := j.run("playurl", url)
	return err
}

// restarted reads where the restart script left the player, in seconds.
func restarted(out string) error {
	at, err := strconv.ParseFloat(out, 64)
	if err != nil || at < 3 {
		return nil
	}
	s := int(at)
	return fmt.Errorf("the player did not go back to the start of the track: it plays at %d:%02d", s/60, s%60)
}

// Volume is the player's sound volume, from 0 to 1. A player with no item
// loaded has none to tell: it is ErrUnsupported then.
func (j *JXA) Volume() (float64, error) {
	s, err := j.run("volume")
	if err != nil {
		return 0, err
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, ErrUnsupported
	}
	return v / 100, nil
}

func (j *JXA) SetVolume(v float64) error {
	_, err := j.run("setvolume", strconv.Itoa(int(math.Round(v*100))))
	return err
}
