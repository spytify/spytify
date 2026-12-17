//go:build windows

package meta

import "testing"

func TestPickSession(t *testing.T) {
	names := []string{"spotify"}
	for _, c := range []struct {
		what string
		ids  []string
		want int
	}{
		{"no session", nil, -1},
		{"named", []string{"Chrome", "Spotify.exe"}, 1},
		{"named wins over an empty id", []string{"", "Spotify.exe"}, 1},
		{"only an empty id", []string{""}, 0},
		{"an empty id beside another app", []string{"Chrome", ""}, 1},
		{"two empty ids", []string{"", ""}, -1},
		{"another app", []string{"Chrome"}, -1},
		{"an id that could not be read", []string{unreadAppID}, -1},
	} {
		if got := pickSession(c.ids, names, func() bool { return true }); got != c.want {
			t.Errorf("%s: pickSession(%q) = %d, want %d", c.what, c.ids, got, c.want)
		}
	}
	if got := pickSession([]string{""}, names, func() bool { return false }); got != -1 {
		t.Errorf("an empty id with the player not running: %d, want -1", got)
	}
}
