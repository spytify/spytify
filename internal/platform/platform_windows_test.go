package platform

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// The capture helper missing next to spytifyd marks its check "missing",
// which the window words for the user (#934); the recorder's error stays
// in Detail for the CLI.
func TestAMissingCaptureHelperIsMarkedMissing(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, c := range (Backends{}).Probe(target.Target{}) {
		if c.ID != proto.CheckHelper {
			continue
		}
		if c.OK || !slices.Equal(c.Args, []string{"missing"}) || c.Detail == "" {
			t.Errorf("capture helper check: %+v, want failed with Args [missing] and the reason in Detail", c)
		}
		return
	}
	t.Fatal("no capture helper check")
}

// The media sessions check fails for a running player with no session of
// its own, which then tells Windows nothing of what it plays, and names the
// sessions there are (#960). A player not running is not looked for.
func TestMediaSessionsCheckLooksForThePlayersSession(t *testing.T) {
	apps := []string{"Browser.App"}
	asked := false
	none := func() (bool, []string, error) { asked = true; return false, apps, nil }
	found := func() (bool, []string, error) { return true, append(apps, "Player.App"), nil }
	failed := func() (bool, []string, error) { return false, nil, errors.New("no answer in 10s") }
	for _, c := range []struct {
		name      string
		answers   error
		running   bool
		isDefault bool
		sessionOf func() (bool, []string, error)
		ok        bool
		args      []string
	}{
		{"no session", nil, true, true, none, false, []string{"no_session", proto.DefaultPlayer, "Browser.App"}},
		{"another player, no session", nil, true, false, none, false, []string{"no_session", "other_player", "Browser.App"}},
		{"session", nil, true, true, found, true, nil},
		{"read failed", nil, true, true, failed, false, nil},
		{"API silent", errors.New("Class not registered"), true, true, none, false, nil},
	} {
		c2 := mediaSessionsCheck(c.answers, c.running, c.isDefault, c.sessionOf)
		if c2.ID != proto.CheckMediaSessions || c2.OK != c.ok || !slices.Equal(c2.Args, c.args) || c2.Detail == "" {
			t.Errorf("%s: %+v", c.name, c2)
		}
	}
	asked = false
	if c := mediaSessionsCheck(nil, false, true, none); !c.OK || asked {
		t.Errorf("player not running: %+v, sessions read: %v", c, asked)
	}
}

// The media session watch knows whether the player runs, so it can say a
// running player with no media session of its own (#960): here the test
// binary stands for a player that runs. New starts nothing, and the capture
// helper is only looked for, so a plain file stands for it.
func TestTheMediaSessionWatchKnowsWhetherThePlayerRuns(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "capture-helper")
	if err := os.WriteFile(helper, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name    string
		running bool
	}{
		{filepath.Base(os.Args[0]), true},
		{"spytify-no-such-player", false},
	} {
		_, np, err := Backends{TapHelper: helper}.New(target.Target{ProcessNames: []string{c.name}})
		if err != nil {
			t.Fatal(err)
		}
		m, ok := np.(*meta.SMTC)
		if !ok {
			t.Fatalf("now playing is a %T", np)
		}
		if m.Running == nil {
			t.Fatalf("%s: the watch cannot tell whether the player runs", c.name)
		}
		if got := m.Running(); got != c.running {
			t.Errorf("%s: running %v, want %v", c.name, got, c.running)
		}
	}
}

// The media session watch hears the player's volume from the capture: the
// Volume Mixer slider, which the capture helper reads as it records, as the
// media session API has none. So a player turned down is said (#755; since
// #907 the volume comes from the running helper). Read or set directly,
// the volume is the running player's, and with no player running nothing
// is started.
func TestTheMediaSessionWatchHearsTheCapturesVolume(t *testing.T) {
	helper := filepath.Join(t.TempDir(), "capture-helper")
	if err := os.WriteFile(helper, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	c, np, err := Backends{TapHelper: helper}.New(target.Target{ProcessNames: []string{"spytify-no-such-player"}})
	if err != nil {
		t.Fatal(err)
	}
	m := np.(*meta.SMTC)
	if m.Mixer == nil {
		t.Fatal("the watch has no volume to follow")
	}
	if got, want := m.Mixer.Volumes(), c.(*capture.Helper).Volumes(); got != want {
		t.Fatalf("the watch follows %v, not the capture's volumes %v", got, want)
	}
	if _, err := m.Volume(); !errors.Is(err, meta.ErrNoPlayer) {
		t.Errorf("volume with no player: %v, want ErrNoPlayer", err)
	}
	if err := m.SetVolume(1); !errors.Is(err, meta.ErrNoPlayer) {
		t.Errorf("set volume with no player: %v, want ErrNoPlayer", err)
	}
}

// Windows can list the player's session with no app id (#965): the check
// fails marked no_app_id, not no_session, whichever player it is, and its
// detail names that session instead of leaving a blank.
func TestMediaSessionsCheckSaysASessionWithNoAppID(t *testing.T) {
	blank := func() (bool, []string, error) { return false, []string{""}, nil }
	for _, isDefault := range []bool{true, false} {
		whose := "other_player"
		if isDefault {
			whose = proto.DefaultPlayer
		}
		c := mediaSessionsCheck(nil, true, isDefault, blank)
		if c.OK || !slices.Equal(c.Args, []string{proto.NoAppID, whose, ""}) || !strings.HasSuffix(c.Detail, "sessions: (no app id)") {
			t.Errorf("default player %v: %+v", isDefault, c)
		}
	}
}
