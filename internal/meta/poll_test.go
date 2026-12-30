package meta

import (
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// Every key a poll is read from is one the poll script writes, and every
// key of a track one the script reads one property at a time.
func TestThePollScriptWritesWhatAPollReads(t *testing.T) {
	keys := func(v any) []string {
		var out []string
		ty := reflect.TypeOf(v)
		for i := range ty.NumField() {
			if tag, ok := ty.Field(i).Tag.Lookup("json"); ok {
				out = append(out, tag)
			}
		}
		return out
	}
	for _, k := range append(keys(playerPoll{}), keys(polledTrack{})...) {
		if !regexp.MustCompile(`[{ ,]` + k + `: `).MatchString(pollScript) {
			t.Errorf("the poll script writes no %q", k)
		}
	}
	for _, k := range keys(polledTrack{}) {
		if !strings.Contains(pollScript, `"`+k+`"`) {
			t.Errorf("the poll script does not read %q one property at a time", k)
		}
	}
}

// A poll's track, as the tracker reads it: trimmed, its artists as lists,
// its length in ms, and a cover only from the web or a local file.
func TestAPollsTrack(t *testing.T) {
	for _, c := range []struct {
		what string
		poll string
		unit string
		want TrackInfo
	}{
		{"no track", `{"running":true,"track":null}`, "", TrackInfo{}},
		{"every field", `{"track":{"id":"7","name":" Song ","artist":" Artist ","album":" Album ","albumArtist":" Band ","duration":200000,"trackNumber":3,"discNumber":2,"year":2020,"artworkUrl":"https://img.example/1","url":"https://open.example/7"}}`, "",
			TrackInfo{ID: "7", Title: "Song", Artists: []string{"Artist"}, Album: "Album", AlbumArtists: []string{"Band"}, TrackNumber: 3, DiscNumber: 2, Year: 2020, LengthMs: 200000, ArtURL: "https://img.example/1", URL: "https://open.example/7"}},
		{"no id, artist, album artist or length", `{"track":{"id":null,"name":"Song","artist":"  ","albumArtist":""}}`, "", TrackInfo{Title: "Song"}},
		{"a length in seconds", `{"track":{"name":"Song","duration":200.5}}`, "s", TrackInfo{Title: "Song", LengthMs: 200500}},
		{"a cover over http", `{"track":{"name":"Song","artworkUrl":"http://img.example/1"}}`, "", TrackInfo{Title: "Song", ArtURL: "http://img.example/1"}},
		{"a cover in a file", `{"track":{"name":"Song","artworkUrl":"file:///C:/Temp/spytify-cover-1"}}`, "", TrackInfo{Title: "Song", ArtURL: "file:///C:/Temp/spytify-cover-1"}},
		{"a cover on a share", `{"track":{"name":"Song","artworkUrl":"file://server/cover"}}`, "", TrackInfo{Title: "Song"}},
		{"a cover of another scheme", `{"track":{"name":"Song","artworkUrl":"ftp://img.example/1"}}`, "", TrackInfo{Title: "Song"}},
	} {
		if got := poll(t, c.poll).info(c.unit); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.what, got, c.want)
		}
	}
}

// A poll's state, whatever its case.
func TestAPollsStatus(t *testing.T) {
	for state, want := range map[string]Status{
		"playing": Playing, "Playing": Playing, "fast forwarding": Playing, "rewinding": Playing,
		"paused": Paused, "PAUSED": Paused, "stopped": Stopped, "": Stopped, "buffering": Stopped,
	} {
		if got := (playerPoll{State: state}).status(); got != want {
			t.Errorf("status(%q) = %v, want %v", state, got, want)
		}
	}
}

// A length with a unit the dictionary does not say is read as with none.
func TestALengthOfAnotherUnit(t *testing.T) {
	for _, c := range []struct {
		d    float64
		unit string
		want int64
	}{
		{243, "min", 243},
		{243.5, "min", 243500},
		{243.4, "ms", 243},
		{0.0004, "s", 0},
	} {
		if got := durationMs(c.d, c.unit); got != c.want {
			t.Errorf("durationMs(%v, %q) = %d, want %d", c.d, c.unit, got, c.want)
		}
	}
}

// A scripting error says what the user can do: macOS's refusal, by any of
// its three wordings, sends them to the Automation settings.
func TestAScriptingErrorIsExplained(t *testing.T) {
	const settings = "macOS does not let spytify read the player: allow it in System Settings > Privacy & Security > Automation ("
	for _, c := range []struct{ err, want string }{
		{"Error -1743", settings + "Error -1743)"},
		{"Not authorized to send Apple events", settings + "Not authorized to send Apple events)"},
		{"the script is not allowed", settings + "the script is not allowed)"},
		{"Error -600: application isn't running", "the player's AppleScript interface failed: Error -600: application isn't running"},
	} {
		if got := explain(c.err); got != c.want {
			t.Errorf("explain(%q) = %q, want %q", c.err, got, c.want)
		}
	}
}

// Where the restart script left the player: under 3 s it went back, and an
// answer that is no number is taken for one.
func TestWhereARestartLeftThePlayer(t *testing.T) {
	for out, want := range map[string]string{
		"2.999": "",
		"3":     "the player did not go back to the start of the track: it plays at 0:03",
		"61.5":  "the player did not go back to the start of the track: it plays at 1:01",
		"none":  "",
		"1e400": "",
	} {
		got := ""
		if err := restarted(out); err != nil {
			got = err.Error()
		}
		if got != want {
			t.Errorf("restarted(%q) = %q, want %q", out, got, want)
		}
	}
}
