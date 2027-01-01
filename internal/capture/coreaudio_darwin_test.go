//go:build darwin

package capture

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/spytify/spytify/internal/target"
)

func TestTapSupported(t *testing.T) {
	cases := map[string]bool{"13.6": false, "14.1.2": false, "14.2": true, "14.4.1": true, "15.0": true, "26.7.1": true}
	for v, want := range cases {
		if got := TapSupported(v); got != want {
			t.Errorf("TapSupported(%q) = %v", v, got)
		}
	}
	if MacOSVersion() == "" {
		t.Fatal("no macOS version from sysctl")
	}
}

// The helper is asked to mute the player and to keep the computer awake
// only when the settings say so.
func TestTapArgs(t *testing.T) {
	player := target.Target{ProcessNames: []string{"Player", "Player Helper"}, BundleID: "org.example.player"}
	got := TapArgs(player, true, true)
	want := []string{"--bundle-id", "org.example.player", "--name", "Player", "--name", "Player Helper", "--mute", "--keep-awake"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v", got)
	}
	got = TapArgs(player, false, false)
	want = []string{"--bundle-id", "org.example.player", "--name", "Player", "--name", "Player Helper"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("with both off, got %v", got)
	}
}

// Before each run, the helper is told of the virtual cable the session made
// the system's default output, and of the output to give back.
func TestTheHelperIsToldOfTheCable(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "spytify-tap")
	if err := os.WriteFile(helper, nil, 0o755); err != nil {
		t.Fatal(err)
	}
	player := target.Target{BundleID: "org.example.player"}
	for _, c := range []struct {
		e    Engaged
		want []string
	}{
		{Engaged{Cable: "VB-Cable", Own: "Speakers"}, []string{"--bundle-id", "org.example.player", "--cable", "VB-Cable", "--back", "Speakers"}},
		{Engaged{Cable: "VB-Cable"}, []string{"--bundle-id", "org.example.player", "--cable", "VB-Cable"}},
		{Engaged{}, []string{"--bundle-id", "org.example.player"}},
	} {
		h, err := NewDarwin(helper, false, false, func() Engaged { return c.e }, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got, _ := h.args(player); !reflect.DeepEqual(got, c.want) {
			t.Errorf("%+v: the helper runs with %v", c.e, got)
		}
	}
	h, err := NewDarwin(helper, false, false, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := h.args(player); !reflect.DeepEqual(got, []string{"--bundle-id", "org.example.player"}) {
		t.Errorf("with the setting off, the helper runs with %v", got)
	}
}
