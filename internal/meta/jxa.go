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
	// app is the media session's app id, for a skipped read.
	app string
	// readPos is the position the player last reported, as of readAt, for
	// a player that dates its reports (Windows' media session). A zero
	// readAt leaves seeks and restarts to the wall clock.
	readPos time.Duration
	readAt  time.Time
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
	// readPos and readAt are the last dated report of the position, for a
	// player that dates them; readStale marks one that came with an
	// earlier item and is no measure of this one.
	readPos   time.Duration
	readAt    time.Time
	readStale bool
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
	// A dated report this close to an item's end, then one under
	// repeatToMs of the same item, is the item played again: a repeat, or
	// the same song twice in a row, whose title never changes.
	endReportMs = 8000
	repeatToMs  = 3000
)

// datedReport compares a player's new dated report of the position with
// its last one, rather than with the wall clock: Windows' media session
// reports the position every few seconds, and its playing or paused status
// up to ten seconds late, so a position worked out from that status
// drifts. Between two reports a playing item moves on as far as the time
// between them and a paused one stays put; only a move that is neither is
// a seek.
func (k *pollTracker) datedReport(p playerPoll, info TrackInfo, pos int64) []Event {
	if info.Empty() || p.readAt.Equal(k.readAt) {
		return nil
	}
	wasPos, wasAt, stale := k.readPos.Milliseconds(), k.readAt, k.readStale
	k.readPos, k.readAt, k.readStale = p.readPos, p.readAt, false
	if stale || wasAt.IsZero() {
		return nil
	}
	now := p.readPos.Milliseconds()
	elapsed := p.readAt.Sub(wasAt).Milliseconds()
	switch {
	case info.LengthMs > 0 && wasPos >= info.LengthMs-endReportMs && wasPos+elapsed >= info.LengthMs-endResetMs && now < repeatToMs:
		// The item ended and began again with no other named: it plays
		// a second time.
		return []Event{{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true}}
	case now < restartToMs && wasPos-now > restartFromMs:
		return []Event{{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true}}
	}
	moved := now - wasPos
	if d := moved - elapsed; (d > seekSlackMs || d < -seekSlackMs) && (moved > seekSlackMs || moved < -seekSlackMs) {
		return []Event{{Kind: Seeked, Track: info, PositionMs: pos}}
	}
	return nil
}

func (k *pollTracker) next(p playerPoll) []Event {
	pos := int64(-1)
	if p.Position != nil {
		pos = int64(math.Round(*p.Position * 1000))
	}
	if !k.started {
		k.started = true
		k.running = p.Running
		if !p.Running {
			return []Event{{Kind: TrackChanged, PositionMs: -1}, {Kind: StatusChanged, Status: Stopped, PositionMs: -1}}
		}
		k.last, k.status, k.lastPos = p.info(k.unit), p.status(), pos
		k.readPos, k.readAt = p.readPos, p.readAt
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
	dated := !p.readAt.IsZero()
	if !equalInfo(info, k.last) {
		if dated && !sameItem(info, k.last) {
			// Windows' media session names the next item seconds before
			// it reports that item's position: the report it comes with
			// is still the last item's.
			k.readPos, k.readAt, k.readStale = p.readPos, p.readAt, true
		}
		k.last = info
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos})
		if dated {
			out = append(out, k.datedReport(p, info, pos)...)
		}
	} else if !info.Empty() && k.status == Playing && k.ask.made(p.at, pos, k.expected(p)) {
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
		// The report that made the restart is not judged again.
		k.readPos, k.readAt, k.readStale = p.readPos, p.readAt, false
	} else if dated {
		out = append(out, k.datedReport(p, info, pos)...)
	} else if !info.Empty() && pos >= 0 && pos < restartToMs && info.LengthMs > 0 && k.lastPos >= info.LengthMs-endResetMs {
		// The item ended; the next one's metadata follows.
	} else if !info.Empty() && pos >= 0 && pos < restartToMs && k.lastPos-pos > restartFromMs {
		out = append(out, Event{Kind: TrackChanged, Track: info, PositionMs: pos, Restart: true})
	} else if expected := k.expected(p); !info.Empty() && pos >= 0 && expected >= 0 {
		if d := pos - expected; d > seekSlackMs || d < -seekSlackMs {
			out = append(out, Event{Kind: Seeked, Track: info, PositionMs: pos})
		}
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
