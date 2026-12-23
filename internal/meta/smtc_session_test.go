package meta

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// A player that runs with no media session tells Windows nothing of what
// it plays: after noSessionFor, the watch says so once, with the sessions
// there are, and says when its session comes (#960).
func TestNoSessionIsSaidOnceThenOver(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	asked := 0
	running := func() bool { asked++; return true }
	apps := func() ([]string, error) { return []string{"Browser.App", "Other.App"}, nil }
	none := playerPoll{}
	session := playerPoll{Running: true}
	var n noSession
	for _, at := range []time.Duration{0, time.Second, 4 * time.Second} {
		if e, ok := n.next(none, t0.Add(at), running, apps); ok {
			t.Fatalf("at %s: %+v", at, e)
		}
	}
	if asked != 0 {
		t.Fatalf("asked whether the player runs %d times before %s", asked, noSessionFor)
	}
	e, ok := n.next(none, t0.Add(noSessionFor), running, apps)
	if !ok || e.Kind != NoMediaSession || e.Facts["smtc.sessions"] != "Browser.App, Other.App" {
		t.Fatalf("at %s: %+v, %v", noSessionFor, e, ok)
	}
	for _, at := range []time.Duration{6 * time.Second, 20 * time.Second, time.Minute} {
		if e, ok := n.next(none, t0.Add(at), running, apps); ok {
			t.Fatalf("said again at %s: %+v", at, e)
		}
	}
	if e, ok := n.next(session, t0.Add(time.Minute), running, apps); !ok || e.Kind != MediaSessionFound {
		t.Fatalf("session came: %+v, %v", e, ok)
	}
	if e, ok := n.next(session, t0.Add(2*time.Minute), running, apps); ok {
		t.Fatalf("session still there: %+v", e)
	}
}

// A player that is not running has no session either: nothing is said, and
// whether it runs is asked once per noSessionFor, not at each read.
func TestNoSessionOfAPlayerNotRunning(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	asked := 0
	running := func() bool { asked++; return false }
	apps := func() ([]string, error) { return nil, nil }
	var n noSession
	for at := time.Duration(0); at <= 20*time.Second; at += 250 * time.Millisecond {
		if e, ok := n.next(playerPoll{}, t0.Add(at), running, apps); ok {
			t.Fatalf("at %s: %+v", at, e)
		}
	}
	if asked != 4 {
		t.Fatalf("asked %d times in 20 s, want 4", asked)
	}
}

// A player that quits after its missing session was said ends the warning:
// it no longer runs with no session.
func TestNoSessionOverWhenThePlayerQuits(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	up := true
	running := func() bool { return up }
	apps := func() ([]string, error) { return nil, errors.New("no answer in 10s") }
	var n noSession
	n.next(playerPoll{}, t0, running, apps)
	e, ok := n.next(playerPoll{}, t0.Add(noSessionFor), running, apps)
	if !ok || e.Kind != NoMediaSession || e.Facts["smtc.sessions"] != "unknown: no answer in 10s" {
		t.Fatalf("said: %+v, %v", e, ok)
	}
	up = false
	if e, ok := n.next(playerPoll{}, t0.Add(2*noSessionFor), running, apps); !ok || e.Kind != MediaSessionFound {
		t.Fatalf("player quit: %+v, %v", e, ok)
	}
}

// Nothing is said without a way to know the player runs, nor on reads that
// failed, nor for a session that answers with no timeline: it is there.
func TestNoSessionNeedsAPlayerWithoutASession(t *testing.T) {
	t0 := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	yes := func() bool { return true }
	apps := func() ([]string, error) { return nil, nil }
	for _, c := range []struct {
		name    string
		p       playerPoll
		running func() bool
	}{
		{"no running", playerPoll{}, nil},
		{"read failed", playerPoll{Error: "no answer in 10s"}, yes},
		{"no timeline", playerPoll{skip: true, Error: errNoTimeline.Error()}, yes},
	} {
		var n noSession
		for at := time.Duration(0); at <= time.Minute; at += time.Second {
			if e, ok := n.next(c.p, t0.Add(at), c.running, apps); ok {
				t.Fatalf("%s at %s: %+v", c.name, at, e)
			}
		}
	}
}

// The watch says the player's missing session, then its session when it
// comes.
func TestSMTCWatchSaysAMissingSession(t *testing.T) {
	old := noSessionFor
	noSessionFor = 0
	t.Cleanup(func() { noSessionFor = old })
	song := fakeRead{s: &smtcSession{Status: "playing", Position: time.Minute, Length: 3 * time.Minute, Title: "Song", Artist: "Artist", Album: "Album"}}
	useSMTC(t, &fakeSMTC{reads: []fakeRead{{}, {}, song}, sessions: []string{"Browser.App"}})
	m := NewSMTC()
	m.Interval = time.Millisecond
	m.Running = func() bool { return true }
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	var got []Event
	timeout := time.After(10 * time.Second)
	for len(got) < 2 {
		select {
		case e := <-events:
			if e.Kind == NoMediaSession || e.Kind == MediaSessionFound {
				got = append(got, e)
			}
		case <-timeout:
			t.Fatalf("events so far: %+v", got)
		}
	}
	if got[0].Kind != NoMediaSession || got[0].Facts["smtc.sessions"] != "Browser.App" || got[1].Kind != MediaSessionFound {
		t.Fatalf("events %+v", got)
	}
}

// A command to a running player with no session says so, and is still no
// player for whoever asks; a player that is not running stays not found.
func TestSMTCControlSaysAMissingSession(t *testing.T) {
	api := &fakeSMTC{replies: []error{ErrNoPlayer, ErrNoPlayer}}
	useSMTC(t, api)
	up := true
	m := NewSMTC()
	m.Running = func() bool { return up }
	m.Target(target.Target{ProcessNames: []string{"player"}})
	if err := m.Control(proto.CmdRestart); !errors.Is(err, ErrNoMediaSession) || !errors.Is(err, ErrNoPlayer) {
		t.Fatalf("running player: %v", err)
	}
	up = false
	if err := m.Control(proto.CmdRestart); errors.Is(err, ErrNoMediaSession) || !errors.Is(err, ErrNoPlayer) {
		t.Fatalf("player not running: %v", err)
	}
}

// The checks find the player's session among the sessions there are, by its
// app id, whatever its case.
func TestSMTCSessionOf(t *testing.T) {
	api := &fakeSMTC{}
	useSMTC(t, api)
	player := target.Target{ProcessNames: []string{"Player.exe"}}
	for _, c := range []struct {
		sessions []string
		want     bool
	}{
		{nil, false},
		{[]string{"Browser.App"}, false},
		{[]string{"Browser.App", "Vendor.PlayerMusic_abc!Player"}, true},
		{[]string{"PLAYER.EXE"}, true},
	} {
		api.sessions = c.sessions
		found, apps, err := SMTCSessionOf(player)
		if err != nil || found != c.want || len(apps) != len(c.sessions) {
			t.Errorf("sessions %v: found %v, apps %v, %v", c.sessions, found, apps, err)
		}
	}
	api.appsErr = errors.New("Class not registered")
	if _, _, err := SMTCSessionOf(player); err == nil {
		t.Error("an API that does not answer gives no error")
	}
}

// Windows can list the player's session with no app id (#965): no player's
// name is found in it, so the missing session is said, marked NoAppID, and
// the sessions name the one with no app id instead of leaving a blank.
func TestNoSessionWithNoAppIDSaysSo(t *testing.T) {
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	running := func() bool { return true }
	for _, c := range []struct {
		sessions []string
		text     string
		noAppID  bool
	}{
		{[]string{""}, "(no app id)", true},
		{[]string{"Browser.App", " "}, "Browser.App, (no app id)", true},
		{[]string{"Browser.App"}, "Browser.App", false},
		{nil, "none", false},
	} {
		apps := func() ([]string, error) { return c.sessions, nil }
		var n noSession
		n.next(playerPoll{}, t0, running, apps)
		e, ok := n.next(playerPoll{}, t0.Add(noSessionFor), running, apps)
		if !ok || e.Kind != NoMediaSession || e.Facts["smtc.sessions"] != c.text || e.NoAppID != c.noAppID {
			t.Errorf("sessions %q: %+v, %v; want %q, NoAppID %v", c.sessions, e, ok, c.text, c.noAppID)
		}
	}
}

// A command to a running player while Windows lists a session with no app
// id says that, not a missing session: the player's settings are not the
// answer (#965). It is still no player for whoever asks.
func TestSMTCControlSaysASessionWithNoAppID(t *testing.T) {
	api := &fakeSMTC{replies: []error{ErrNoPlayer, ErrNoPlayer}, sessions: []string{""}}
	useSMTC(t, api)
	m := NewSMTC()
	m.Running = func() bool { return true }
	m.Target(target.Target{ProcessNames: []string{"player"}})
	if err := m.Control(proto.CmdRestart); !errors.Is(err, ErrNoAppID) || errors.Is(err, ErrNoMediaSession) || !errors.Is(err, ErrNoPlayer) {
		t.Fatalf("session with no app id: %v", err)
	}
	api.sessions = []string{"Browser.App"}
	if err := m.Control(proto.CmdRestart); !errors.Is(err, ErrNoMediaSession) || errors.Is(err, ErrNoAppID) {
		t.Fatalf("no session of the player's: %v", err)
	}
}
