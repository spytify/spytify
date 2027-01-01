package meta

import (
	"reflect"
	"testing"

	"github.com/godbus/dbus/v5"
)

// What a field of another type, or blank, gives; how a year and a cover
// are read.
func TestParseMetadataFields(t *testing.T) {
	type md = map[string]dbus.Variant
	v := dbus.MakeVariant
	for _, c := range []struct {
		name string
		in   md
		want TrackInfo
	}{
		{"a blank artist", md{"xesam:artist": v(" \t")}, TrackInfo{}},
		{"an artist of another type", md{"xesam:artist": v(int32(1))}, TrackInfo{}},
		{"a list of blank artists", md{"xesam:albumArtist": v([]string{" ", ""})}, TrackInfo{}},
		{"an id as a string", md{"mpris:trackid": v("/track/1")}, TrackInfo{ID: "/track/1"}},
		{"an id of another type", md{"mpris:trackid": v(int64(1))}, TrackInfo{}},
		{"a title trimmed", md{"xesam:title": v("  Song  "), "xesam:album": v(" Album ")}, TrackInfo{Title: "Song", Album: "Album"}},
		{"numbers of each type", md{"xesam:trackNumber": v(uint32(4)), "xesam:discNumber": v(int32(2)), "mpris:length": v(uint64(5_000_000))}, TrackInfo{TrackNumber: 4, DiscNumber: 2, LengthMs: 5000}},
		{"a length as text", md{"mpris:length": v("5000000")}, TrackInfo{}},
		{"a year alone", md{"xesam:contentCreated": v("2011")}, TrackInfo{Year: 2011}},
		{"a date and time", md{"xesam:contentCreated": v("1999-03-01T00:00:00Z")}, TrackInfo{Year: 1999}},
		{"a year too short", md{"xesam:contentCreated": v("201")}, TrackInfo{}},
		{"no year", md{"xesam:contentCreated": v("unknown")}, TrackInfo{}},
		{"a cover on the web", md{"mpris:artUrl": v("http://img.example/c.jpg")}, TrackInfo{ArtURL: "http://img.example/c.jpg"}},
		{"a cover file", md{"mpris:artUrl": v("file:///tmp/c.jpg")}, TrackInfo{ArtURL: "file:///tmp/c.jpg"}},
		{"a cover that is no URL", md{"mpris:artUrl": v("http://[::1")}, TrackInfo{}},
		{"a cover of another scheme", md{"mpris:artUrl": v("data:image/png;base64,AA")}, TrackInfo{}},
		{"an address", md{"xesam:url": v("https://open.example/t")}, TrackInfo{URL: "https://open.example/t"}},
	} {
		if got := ParseMetadata(v(c.in)); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}

// Each integer type D-Bus gives is a number, and a float one cut to it;
// anything else is not.
func TestToInt64(t *testing.T) {
	for _, c := range []struct {
		in   any
		want int64
		ok   bool
	}{
		{int64(-5), -5, true},
		{uint64(5), 5, true},
		{int32(-6), -6, true},
		{uint32(6), 6, true},
		{int(7), 7, true},
		{float64(7.9), 7, true},
		{int16(8), 0, false},
		{"9", 0, false},
		{nil, 0, false},
	} {
		if got, ok := toInt64(c.in); got != c.want || ok != c.ok {
			t.Errorf("toInt64(%#v) = %d, %v; want %d, %v", c.in, got, ok, c.want, c.ok)
		}
	}
}
