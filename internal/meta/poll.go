package meta

import (
	"math"
	"strings"
	"time"
)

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
