// Package meta reads what the target player says it is playing through the
// OS-level now-playing interface (MPRIS on Linux), and sends it transport
// commands. It never decides where a track ends; the core does that from
// the audio, using the declared length as a hint.
package meta

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// Status is the player's playback status.
type Status string

const (
	Playing Status = "Playing"
	Paused  Status = "Paused"
	Stopped Status = "Stopped"
)

// TrackInfo is the metadata the player exposes for the current item.
type TrackInfo struct {
	ID           string
	Title        string
	Artists      []string
	Album        string
	AlbumArtists []string
	TrackNumber  int
	DiscNumber   int
	Year         int
	LengthMs     int64
	ArtURL       string
	URL          string
}

// Empty reports whether no item is loaded.
func (t TrackInfo) Empty() bool { return t.ID == "" && t.Title == "" }

// Artist is the first artist, or "".
func (t TrackInfo) Artist() string {
	if len(t.Artists) == 0 {
		return ""
	}
	return t.Artists[0]
}

// IsAdvert applies the generic advert rule: the item id or URL carries an
// "ad" path or URI segment, as players expose for sponsored items
// (/<vendor>/ad/<n>, <vendor>:ad:<n>). No player name is involved.
func (t TrackInfo) IsAdvert() bool {
	for _, s := range []string{t.ID, t.URL} {
		s = strings.ToLower(s)
		if s == "" {
			continue
		}
		for _, part := range strings.FieldsFunc(s, func(r rune) bool { return r == '/' || r == ':' }) {
			if part == "ad" || part == "ads" {
				return true
			}
		}
	}
	return false
}

// Kind of a metadata event.
type Kind int

const (
	// TrackChanged carries the metadata of the item now loaded. The same
	// ID again means the metadata of the current item was refreshed.
	TrackChanged Kind = iota
	// StatusChanged carries a new playback status.
	StatusChanged
	// PlayerGone means the player's interface disappeared.
	PlayerGone
	// PlayerAppeared means the player's interface is (back) on the bus.
	PlayerAppeared
	// Seeked means the position of the current item jumped to PositionMs
	// for another reason than playing on (the user dragged the track bar).
	// A jump back to the start is a TrackChanged with Restart instead.
	Seeked
	// VolumeChanged carries the player's own volume, from 0 to 1, when it
	// is first known and each time it changes. A player with no item
	// loaded reports none.
	VolumeChanged
	// NoTimeline says the player's media session answered with no
	// timeline, in Facts: Windows only, once per watch (#933).
	NoTimeline
	// NoMediaSession says the player runs but publishes no media session,
	// so nothing tells what it plays; Facts name the sessions there are.
	// Windows only, once until MediaSessionFound (#960).
	NoMediaSession
	// MediaSessionFound says a NoMediaSession is over: the player's media
	// session is there, or the player quit.
	MediaSessionFound
)

// Event is one change reported by a backend. The core stamps it with the
// capture sample count when it arrives.
type Event struct {
	Kind   Kind
	Track  TrackInfo
	Status Status
	// PositionMs is the playback position when known, or -1.
	PositionMs int64
	// Restart marks a TrackChanged for the same item started again from
	// its beginning: repeat one, or a seek back to the start.
	Restart bool
	// Volume is the player's own volume, for VolumeChanged.
	Volume float64
	// Facts say what the backend knew, for NoTimeline and NoMediaSession.
	Facts map[string]string
	// NoAppID marks a NoMediaSession while Windows lists a media session
	// with no app id: it cannot be told to be the player's, and the
	// player's settings are then not the answer (#965).
	NoAppID bool
}

// NowPlaying is one OS metadata backend.
type NowPlaying interface {
	// Watch starts watching the target. The first events describe the
	// current state: a TrackChanged (possibly empty) then a StatusChanged.
	Watch(ctx context.Context, t target.Target) (<-chan Event, error)
	Control(cmd proto.PlayerCmd) error
	Volume() (float64, error)
	SetVolume(v float64) error
}

var (
	ErrUnsupported = errors.New("not supported by this backend")
	ErrNoPlayer    = errors.New("player interface not found")
	// ErrNoMediaSession is a player that runs with no media session on
	// Windows; it is an ErrNoPlayer too.
	ErrNoMediaSession = fmt.Errorf("%w: the player runs but publishes no Windows media session", ErrNoPlayer)
	// ErrNoAppID is a player that runs while Windows lists a media session
	// with no app id, which cannot be told to be the player's (#965); it is
	// an ErrNoPlayer too.
	ErrNoAppID = fmt.Errorf("%w: Windows lists a media session with no app id, which cannot be matched to the player", ErrNoPlayer)
)

func equalInfo(a, b TrackInfo) bool {
	return a.ID == b.ID && a.Title == b.Title && a.Album == b.Album && a.LengthMs == b.LengthMs &&
		strings.Join(a.Artists, "\x00") == strings.Join(b.Artists, "\x00") && a.ArtURL == b.ArtURL
}

// sameItem tells whether two infos name the same item, whatever their cover
// or length says.
func sameItem(a, b TrackInfo) bool {
	if a.ID != "" || b.ID != "" {
		return a.ID == b.ID
	}
	return a.Title == b.Title && a.Album == b.Album && strings.Join(a.Artists, "\x00") == strings.Join(b.Artists, "\x00")
}
