// Package fake replays a scripted timeline as a player would: audio frames
// for the capture side and now-playing events for the metadata side, with
// the notification offsets, gaps, adverts, pauses and format changes the
// scenarios need. It replaces v1's fake player.
package fake

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"sort"

	"github.com/spytify/spytify/internal/pcm"
)

// Timeline is the JSON scenario format of testdata/timelines.
type Timeline struct {
	Name     string `json:"name"`
	Rate     int    `json:"rate"`
	Channels int    `json:"channels"`
	Sample   string `json:"sample"` // s16 (default) or f32
	LeadInMs int64  `json:"lead_in_ms"`
	TailMs   int64  `json:"tail_ms"`
	Seed     int64  `json:"seed"`
	// PauseSilence makes the stream carry silence while paused, as some
	// players do; otherwise no frames flow during a pause.
	PauseSilence bool `json:"pause_silence"`
	// Volume is the player's volume when it starts, from 0 to 1 (1 when
	// unset).
	Volume *float64 `json:"volume"`
	// Start is where the player already is when a session begins, as a
	// real player plays before Spytify records it. Unset, a session begins
	// at the timeline's start.
	Start    *Start         `json:"start"`
	Items    []Item         `json:"items"`
	Actions  []Action       `json:"actions"`
	Settings map[string]any `json:"settings"`
	Expect   []Expect       `json:"expect"`
	// Variants run the same timeline again with other settings and
	// expectations, such as each recorder.duplicates policy.
	Variants []Variant `json:"variants"`
	// Takes, when set, is how many takes the session must announce: a
	// player that is heard to start an item over more often than it did
	// makes more takes than items.
	Takes *int `json:"takes"`

	// session is the "media_session" block, nil without one: the player
	// tells its media session what it plays as the block says, and the
	// recorder hears it through the Windows watch (sessionSink).
	session *Behavior
	// replay is the block's capture, played in place of its reports; nil
	// without one.
	replay *replay

	dir string
}

// Item is one track, advert or podcast in the play queue.
type Item struct {
	ID          string   `json:"id"`
	Kind        string   `json:"kind"` // track (default), ad, podcast
	Artist      string   `json:"artist"`
	Artists     []string `json:"artists"`
	Title       string   `json:"title"`
	Album       string   `json:"album"`
	TrackNumber int      `json:"track_number"`
	Year        int      `json:"year"`
	LengthMs    int64    `json:"length_ms"`
	GapMs       int64    `json:"gap_ms"`
	// NotifyOffsetMs moves the now-playing notification relative to the
	// first sample of the item: negative is early, positive is late.
	NotifyOffsetMs int64 `json:"notify_offset_ms"`
	// JitterMs adds a seeded random offset in [-JitterMs, +JitterMs].
	JitterMs int64 `json:"jitter_ms"`
	// Rate and Channels play this item in another format than the
	// timeline's.
	Rate      int    `json:"rate"`
	Channels  int    `json:"channels"`
	FadeMs    *int64 `json:"fade_ms"`
	Seed      int64  `json:"seed"`
	WAV       string `json:"wav"`
	PauseAtMs int64  `json:"pause_at_ms"`
	PauseMs   int64  `json:"pause_ms"`
	// PauseNotifyMs moves the Paused notification relative to the moment
	// the audio stops; DesyncMs moves the Playing notification relative to
	// the moment it resumes. Negative is early.
	PauseNotifyMs int64 `json:"pause_notify_ms"`
	DesyncMs      int64 `json:"desync_ms"`
	// SeekAtMs and SeekToMs drag the track bar: SeekAtMs into the item,
	// playback jumps to SeekToMs, forward or back.
	SeekAtMs int64 `json:"seek_at_ms"`
	SeekToMs int64 `json:"seek_to_ms"`
	// LeadMs is silence at the start of the item's own audio, inside its
	// length, as in a master that begins quietly.
	LeadMs int64 `json:"lead_ms"`
	// MuteAtMs and MuteMs mute the player in its own volume for MuteMs,
	// from MuteAtMs into the item's audio: its samples are zeros, and it
	// says nothing of it, as on Windows, where the media session has no
	// volume and the Volume Mixer slider does not move (#927).
	MuteAtMs int64 `json:"mute_at_ms"`
	MuteMs   int64 `json:"mute_ms"`
	// StallMs holds the player at the item's start this long before it
	// plays it: it names the item and says it plays, at 0:00, and plays
	// zeros. Its media session keeps dating its reports at 0:00 meanwhile,
	// as the player did with an ad that took 90 s to come.
	StallMs int64 `json:"stall_ms"`
	// RenameAtMs and RenameTo give the item another item's name RenameAtMs
	// into its audio: from then on the player shows item RenameTo's title,
	// artists, album, track number and cover, while the item plays on, its
	// length and position its own, as the player did with an ad, which took
	// the next track's name 5 s in (#1132). The item keeps its id, so a
	// player that says ids (MPRIS) says the same item was renamed; a
	// media session ("media_session") says no id.
	RenameAtMs int64 `json:"rename_at_ms"`
	RenameTo   int   `json:"rename_to"`
	// Art is the item's cover, relative to the timeline, or "none". Left
	// empty, a track gets one of the covers in ../covers, picked from the
	// timeline's seed; an ad gets none.
	Art string `json:"art"`
	// Video is the item's music video, which the player plays in its
	// place in its video mode (media_session.video).
	Video *Video `json:"video"`
}

// Video is an item's music video, as the player played one in its video
// mode on 2027-01-01, a setting of its own: its media session names the
// video, whose title and album may differ from the track's (a single's
// name for its album), with a frame of it in a square for its cover,
// letterboxed or squeezed into it (#1131, testdata/timelines/video.json),
// and its sound is the video's: the track, with the video's own sound
// before it and after it.
type Video struct {
	// Title and Album name the video; empty, as the track.
	Title string `json:"title"`
	Album string `json:"album"`
	// Art is its cover, relative to the timeline; empty, the track's.
	Art string `json:"art"`
	// LengthMs is the video's length: IntroMs of its own sound, the
	// track's, then its own sound to its end.
	LengthMs int64 `json:"length_ms"`
	IntroMs  int64 `json:"intro_ms"`
	// TrackFirstMs names the track, with its album, cover and length,
	// this long before the video: the player did for 2 of the 7 videos it
	// played, 95 to 227 ms before.
	TrackFirstMs int64 `json:"track_first_ms"`
}

// Start puts the player AtMs into item Item when a session begins, playing,
// or Paused there until it is sent a command (play, restart, next...). The
// lead-in, the items before and the item's own pause or seek before AtMs
// are not played. Actions' at_ms count from the session's start.
type Start struct {
	Item   int   `json:"item"`
	AtMs   int64 `json:"at_ms"`
	Paused bool  `json:"paused"`
}

// Action is a command a test sends to the core while the timeline plays.
type Action struct {
	AtMs int64  `json:"at_ms"`
	Cmd  string `json:"cmd"`
}

// Expect is the manifest entry for one item: saved as a file whose audio
// matches the item, saved by itself as "<title> (partial)" when Partial is
// set too, or skipped with a reason.
type Expect struct {
	Item    int    `json:"item"`
	Saved   bool   `json:"saved"`
	Partial bool   `json:"partial,omitempty"`
	Reason  string `json:"reason,omitempty"`
}

// Variant overrides settings and the manifest for one more run.
type Variant struct {
	Name     string         `json:"name"`
	Settings map[string]any `json:"settings"`
	Expect   []Expect       `json:"expect"`
	// Files is the number of audio files the run must leave, when the
	// manifest alone cannot say (an overwrite leaves one file for two
	// saved items).
	Files *int `json:"files"`
}

// Load reads a timeline file.
func Load(path string) (*Timeline, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tl Timeline
	if err := json.Unmarshal(b, &tl); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	session, ok, err := parseBehavior(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if ok {
		tl.session = &session
	}
	// Absolute, so an item's art, relative to the timeline, makes a file
	// URL that reaches it whatever the working folder.
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	tl.dir = dir
	if tl.session != nil && tl.session.Capture != "" {
		capture := tl.session.Capture
		if !filepath.IsAbs(capture) {
			capture = filepath.Join(dir, capture)
		}
		if tl.replay, err = loadReplay(capture, tl.session.CaptureFromMs); err != nil {
			return nil, err
		}
	}
	return &tl, tl.validate()
}

func (tl *Timeline) validate() error {
	// The covers a player shows: shuffled by the seed, so the same on every
	// run, and repeated only once all are used.
	covers, _ := filepath.Glob(filepath.Join(tl.dir, "..", "covers", "*.jpg"))
	sort.Strings(covers)
	for i, c := range covers {
		if abs, err := filepath.Abs(c); err == nil {
			covers[i] = abs
		}
	}
	order := rand.New(rand.NewSource(tl.Seed)).Perm(len(covers))
	next := 0
	if tl.Rate == 0 {
		tl.Rate = 44100
	}
	if tl.Channels == 0 {
		tl.Channels = 2
	}
	if len(tl.Items) == 0 {
		return fmt.Errorf("timeline %q has no items", tl.Name)
	}
	for i := range tl.Items {
		it := &tl.Items[i]
		if it.Kind == "" {
			it.Kind = "track"
		}
		if it.WAV == "" && it.LengthMs <= 0 {
			return fmt.Errorf("item %d: length_ms is required without a wav", i)
		}
		if it.LeadMs < 0 || (it.WAV == "" && it.LeadMs >= it.LengthMs) {
			return fmt.Errorf("item %d: lead_ms must be under length_ms", i)
		}
		if it.MuteAtMs < 0 || it.MuteMs < 0 {
			return fmt.Errorf("item %d: mute_at_ms and mute_ms cannot be negative", i)
		}
		if it.StallMs < 0 {
			return fmt.Errorf("item %d: stall_ms cannot be negative", i)
		}
		if err := tl.checkRename(i); err != nil {
			return err
		}
		if it.ID == "" {
			kind := "track"
			if it.Kind == "ad" {
				kind = "ad"
			} else if it.Kind == "podcast" {
				kind = "episode"
			}
			it.ID = fmt.Sprintf("/com/fake/%s/%d", kind, i+1)
		}
		if it.Seed == 0 {
			it.Seed = tl.Seed*1000 + int64(i) + 1
		}
		switch {
		case it.Art == "none":
			it.Art = ""
		case it.Art != "" && !filepath.IsAbs(it.Art):
			it.Art = filepath.Join(tl.dir, it.Art)
		case it.Art == "" && it.Kind != "ad" && len(covers) > 0:
			it.Art = covers[order[next%len(covers)]]
			next++
		}
		if len(it.Artists) == 0 && it.Artist != "" {
			it.Artists = []string{it.Artist}
		}
		if v := it.Video; v != nil {
			if v.Title == "" {
				v.Title = it.Title
			}
			if v.Album == "" {
				v.Album = it.Album
			}
			switch {
			case v.Art == "":
				v.Art = it.Art
			case !filepath.IsAbs(v.Art):
				v.Art = filepath.Join(tl.dir, v.Art)
			}
			if v.IntroMs < 0 || v.TrackFirstMs < 0 {
				return fmt.Errorf("item %d: video: a time is negative", i)
			}
		}
	}
	return tl.checkStart()
}

// video is item i's video when the player plays it in its place: in its
// video mode; nil otherwise.
func (tl *Timeline) video(i int) *Video {
	if tl.session == nil || !tl.session.Video {
		return nil
	}
	return tl.Items[i].Video
}

// soundtrack is the sound of item i's video v, whose track's audio is
// track, in format f: its own sound, the track, then its own sound to its
// end.
func (tl *Timeline) soundtrack(i int, v *Video, f pcm.Format, track []byte) ([]byte, error) {
	it := tl.Items[i]
	intro := f.FramesFromMs(v.IntroMs)
	outro := f.FramesFromMs(v.LengthMs) - intro - int64(len(track)/f.FrameBytes())
	if outro < 0 {
		return nil, fmt.Errorf("item %d: video: length_ms is shorter than intro_ms and the track", i)
	}
	own := func(seed int64, frames int64) []byte {
		return pcm.Synth{Seed: seed, FadeInMs: 30, FadeOut: 30}.Render(f, frames)
	}
	out := append(own(-it.Seed, intro), track...)
	return append(out, own(-it.Seed-1, outro)...), nil
}

// checkStart says whether the timeline's start is within it. A WAV item's
// length is known once its audio is read: NewPlayer checks again then.
func (tl *Timeline) checkStart() error {
	st := tl.Start
	if st == nil {
		return nil
	}
	if st.Item < 0 || st.Item >= len(tl.Items) {
		return fmt.Errorf("start: item %d is not in the timeline", st.Item)
	}
	if it := tl.Items[st.Item]; st.AtMs < 0 || (it.LengthMs > 0 && st.AtMs >= it.LengthMs) {
		return fmt.Errorf("start: at_ms must be within item %d", st.Item)
	}
	return nil
}

// checkRename says whether item i's rename, if any, names another item of
// the timeline within the item's audio. A pause or a seek would move where
// it lands: an item that renames itself has neither.
func (tl *Timeline) checkRename(i int) error {
	it := tl.Items[i]
	switch {
	case it.RenameAtMs < 0:
		return fmt.Errorf("item %d: rename_at_ms cannot be negative", i)
	case it.RenameAtMs == 0:
		return nil
	case it.RenameTo < 0 || it.RenameTo >= len(tl.Items) || it.RenameTo == i:
		return fmt.Errorf("item %d: rename_to must be another item of the timeline", i)
	case it.WAV == "" && it.RenameAtMs >= it.LengthMs:
		return fmt.Errorf("item %d: rename_at_ms must be under length_ms", i)
	case it.PauseMs > 0 || it.SeekAtMs > 0:
		return fmt.Errorf("item %d: rename_at_ms cannot be used with a pause or a seek", i)
	}
	return nil
}

// Format is the base stream format.
func (tl *Timeline) Format() pcm.Format {
	f := pcm.Format{Rate: tl.Rate, Channels: tl.Channels, Sample: pcm.S16LE}
	if tl.Sample == "f32" {
		f.Sample = pcm.F32LE
	}
	return f
}

// ItemAudio is the full audio of item i, as a recording of it should be.
func (tl *Timeline) ItemAudio(i int) (pcm.Format, []byte, error) {
	it := tl.Items[i]
	if it.WAV != "" {
		path := it.WAV
		if !filepath.IsAbs(path) {
			path = filepath.Join(tl.dir, path)
		}
		return pcm.ReadWAV(path)
	}
	f := tl.Format()
	if it.Rate != 0 {
		f.Rate = it.Rate
	}
	if it.Channels != 0 {
		f.Channels = it.Channels
	}
	fade := int64(30)
	if it.FadeMs != nil {
		fade = *it.FadeMs
	}
	frames := f.FramesFromMs(it.LengthMs)
	lead := f.FramesFromMs(it.LeadMs)
	audio := make([]byte, lead*int64(f.FrameBytes()), frames*int64(f.FrameBytes()))
	return f, append(audio, pcm.Synth{Seed: it.Seed, FadeInMs: fade, FadeOut: fade}.Render(f, frames-lead)...), nil
}
