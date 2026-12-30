package meta

import (
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// smtcPoller turns session reads into polls, in the shape the macOS poller
// gives, so pollTracker turns both into events. SMTC has no track id and
// reports the position as of its last update; the cover is a thumbnail,
// saved to a temporary file once per track.
type smtcPoller struct {
	lastKey, cover, coverFile, coverKey string
}

func (p *smtcPoller) poll(api smtcAPI, names []string, now time.Time) playerPoll {
	out := playerPoll{at: now}
	// A read that fails after finding the session still gives what it read.
	s, err := api.session(names)
	if err != nil {
		out.Error = err.Error()
	}
	if errors.Is(err, errNoTimeline) || errors.Is(err, errNoPlaybackInfo) {
		out.skip = true
		out.noTimeline = errors.Is(err, errNoTimeline)
		if s != nil {
			out.State, out.app = s.Status, s.App
		}
		return out
	}
	if s == nil {
		return out
	}
	out.Running = true
	out.State = s.Status
	out.reported, out.reportPos = s.Updated, s.Position
	pos := s.Position
	if s.Status == "playing" && !s.Updated.IsZero() {
		pos += now.Sub(s.Updated)
	}
	secs := max(0, pos.Seconds())
	out.Position = &secs
	if s.Title == "" {
		return out
	}
	key := s.Artist + "|" + s.Album + "|" + s.Title
	if key != p.lastKey {
		p.lastKey, p.cover, p.coverKey = key, "", ""
	}
	// The thumbnail often comes a moment after the title; a cover that
	// cannot be read is tried once per track and never costs the track.
	if p.cover == "" && s.Thumbnail != nil && p.coverKey != key {
		p.coverKey = key
		p.removeCover()
		if u, err := p.saveCover(s.Thumbnail); err != nil {
			out.Error = "cover: " + err.Error()
		} else {
			p.cover = u
		}
	}
	length := math.Round(float64(s.Length) / float64(time.Millisecond))
	out.Track = &polledTrack{
		Name: s.Title, Artist: s.Artist, Album: s.Album, AlbumArtist: s.AlbumArtist,
		Duration: &length, TrackNumber: s.TrackNumber, ArtworkURL: p.cover,
	}
	return out
}

func (p *smtcPoller) saveCover(read func() ([]byte, error)) (string, error) {
	data, err := read()
	if err != nil {
		return "", err
	}
	f, err := os.CreateTemp("", "spytify-cover-")
	if err != nil {
		return "", err
	}
	p.coverFile = f.Name()
	if _, err := f.Write(data); err != nil {
		f.Close()
		p.removeCover()
		return "", err
	}
	if err := f.Close(); err != nil {
		p.removeCover()
		return "", err
	}
	return fileURL(p.coverFile), nil
}

func (p *smtcPoller) removeCover() {
	if p.coverFile != "" {
		os.Remove(p.coverFile)
		p.coverFile = ""
	}
}

// fileURL is path as a file URL: file:///C:/Users/... on Windows.
func fileURL(path string) string {
	p := filepath.ToSlash(path)
	if !strings.HasPrefix(p, "/") {
		p = "/" + p
	}
	return (&url.URL{Scheme: "file", Path: p}).String()
}
