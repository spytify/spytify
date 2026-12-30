package meta

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/godbus/dbus/v5"
)

func parseStatus(v dbus.Variant) Status {
	s, _ := v.Value().(string)
	switch s {
	case "Playing":
		return Playing
	case "Paused":
		return Paused
	}
	return Stopped
}

// ParseMetadata reads an MPRIS Metadata map, tolerating the type variations
// players use (int64 or uint64 lengths, a string or a list of artists).
func ParseMetadata(v dbus.Variant) TrackInfo {
	md, _ := v.Value().(map[string]dbus.Variant)
	var t TrackInfo
	str := func(k string) string {
		if x, ok := md[k]; ok {
			switch s := x.Value().(type) {
			case string:
				return s
			case dbus.ObjectPath:
				return string(s)
			}
		}
		return ""
	}
	list := func(k string) []string {
		x, ok := md[k]
		if !ok {
			return nil
		}
		switch s := x.Value().(type) {
		case []string:
			var out []string
			for _, a := range s {
				if a = strings.TrimSpace(a); a != "" {
					out = append(out, a)
				}
			}
			return out
		case string:
			if s = strings.TrimSpace(s); s != "" {
				return []string{s}
			}
		}
		return nil
	}
	num := func(k string) int64 {
		if x, ok := md[k]; ok {
			n, _ := toInt64(x.Value())
			return n
		}
		return 0
	}
	t.ID = str("mpris:trackid")
	if t.ID == "/org/mpris/MediaPlayer2/TrackList/NoTrack" {
		// The spec's "no track": whatever else the map still holds is
		// the item that ended.
		return TrackInfo{}
	}
	t.Title = strings.TrimSpace(str("xesam:title"))
	t.Artists = list("xesam:artist")
	t.Album = strings.TrimSpace(str("xesam:album"))
	t.AlbumArtists = list("xesam:albumArtist")
	t.TrackNumber = int(num("xesam:trackNumber"))
	t.DiscNumber = int(num("xesam:discNumber"))
	t.LengthMs = num("mpris:length") / 1000
	t.ArtURL = str("mpris:artUrl")
	t.URL = str("xesam:url")
	if created := str("xesam:contentCreated"); len(created) >= 4 {
		var y int
		if _, err := fmt.Sscanf(created[:4], "%d", &y); err == nil {
			t.Year = y
		}
	}
	if u, err := url.Parse(t.ArtURL); err != nil || (u.Scheme != "http" && u.Scheme != "https" && u.Scheme != "file") {
		t.ArtURL = ""
	}
	return t
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case uint64:
		return int64(n), true
	case int32:
		return int64(n), true
	case uint32:
		return int64(n), true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	}
	return 0, false
}
