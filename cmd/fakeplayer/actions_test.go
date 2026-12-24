package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/bus"
	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/pkg/proto"
)

func loadTimeline(t *testing.T, body string) (*fake.Timeline, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "timeline.json")
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	tl, err := fake.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	return tl, path
}

// stream notes where in the stream each title starts.
type stream struct {
	mu     sync.Mutex
	frames int64
	rate   int64
	starts map[string]int64
}

func (s *stream) Chunk(_ context.Context, c capture.Chunk) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.frames += int64(len(c.Data) / c.Format.FrameBytes())
	s.rate = int64(c.Format.Rate)
	return nil
}

func (s *stream) Event(_ context.Context, e meta.Event) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e.Kind == meta.TrackChanged && !e.Track.Empty() {
		if s.starts == nil {
			s.starts = map[string]int64{}
		}
		s.starts[e.Track.Title] = s.frames
	}
	return nil
}

// startMs is where title started in the stream.
func (s *stream) startMs(t *testing.T, title string) int64 {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	f, ok := s.starts[title]
	if !ok || s.rate == 0 {
		t.Fatalf("%q never started: %v", title, s.starts)
	}
	return f * 1000 / s.rate
}

// A timeline's action goes through the recorder as a client's
// player.control, when its moment of the stream is heard: outputLead after
// the player wrote it.
func TestAnActionIsSentThroughTheRecorderWhenItsMomentIsHeard(t *testing.T) {
	dir, err := os.MkdirTemp("", "fp") // macOS caps socket paths at 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	type call struct {
		method string
		cmd    proto.PlayerCmd
		at     time.Time
	}
	var mu sync.Mutex
	var calls []call
	srv := bus.NewServer(func(_ context.Context, method string, params json.RawMessage) (any, error) {
		var p proto.PlayerControlParams
		_ = json.Unmarshal(params, &p)
		mu.Lock()
		calls = append(calls, call{method, p.Cmd, time.Now()})
		mu.Unlock()
		return proto.Empty{}, nil
	}, t.Logf)
	socket := filepath.Join(dir, "s.sock")
	if err := srv.ListenUnix(socket); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })

	tl, _ := loadTimeline(t, `{"name": "t", "items": [{"title": "A", "length_ms": 3000}]}`)
	p, err := fake.NewPlayer(tl, true)
	if err != nil {
		t.Fatal(err)
	}
	p.Lead = outputLead
	wait := sendActions(p, []fake.Action{{AtMs: 1000, Cmd: "next"}}, 0, socket)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	start := time.Now()
	_ = p.Run(ctx, &stream{})
	wait()

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 1 || calls[0].method != proto.MethodPlayerControl || calls[0].cmd != proto.CmdNext {
		t.Fatalf("the recorder got %+v, want one player.control next", calls)
	}
	// Written 300 ms ahead, at 700 ms, and heard at 1000 ms.
	if d := calls[0].at.Sub(start); d < 950*time.Millisecond || d > 3*time.Second {
		t.Errorf("sent %v after the stream began, want when 1000 ms of it is heard", d)
	}
}

func TestAnActionNotSentSaysWhy(t *testing.T) {
	a := fake.Action{AtMs: 10000, Cmd: "next"}
	if got := sendAction("", a); !strings.HasSuffix(got, " fakeplayer: timeline: player.control next at 10000 ms, not sent: no --recorder") {
		t.Errorf("with no recorder: %q", got)
	}
	dir := t.TempDir()
	if got := sendAction(filepath.Join(dir, "none.sock"), a); !strings.Contains(got, "player.control next at 10000 ms, through the recorder: ") {
		t.Errorf("with no recorder listening: %q", got)
	}
}

// The user's actions in the player happen where the timeline puts them
// among its items, however long the lead-in this program plays.
func TestThePlayerDoesTheUsersActionsWhereTheTimelinePutsThem(t *testing.T) {
	for _, added := range []int64{0, 1500} {
		tl, _ := loadTimeline(t, `{"name": "t", "lead_in_ms": 500, "items": [{"title": "A", "length_ms": 3000}, {"title": "B", "length_ms": 1000}]}`)
		tl.LeadInMs += added
		p, err := fake.NewPlayer(tl, false)
		if err != nil {
			t.Fatal(err)
		}
		actInPlayer(p, []fake.Action{{AtMs: 1500, Cmd: "next"}}, added)
		var s stream
		if err := p.Run(context.Background(), &s); err != nil {
			t.Fatal(err)
		}
		// 1 s into A, as with the timeline's own lead-in.
		if into := s.startMs(t, "B") - s.startMs(t, "A"); into < 1000 || into > 1100 {
			t.Errorf("lead-in %d ms longer: B started %d ms into A, want 1000", added, into)
		}
	}
}

func TestTheTimelinesPlayerActionsAreRead(t *testing.T) {
	dir := t.TempDir()
	write := func(s string) string {
		p := filepath.Join(dir, "t.json")
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
		return p
	}
	if a, err := loadPlayerActions(write(`{"name": "x", "items": []}`)); err != nil || a != nil {
		t.Fatalf("none: %v, %v", a, err)
	}
	a, err := loadPlayerActions(write(`{"player_actions": [{"at_ms": 5000, "cmd": "pause"}, {"at_ms": 5000, "cmd": "restart"}]}`))
	if want := []fake.Action{{AtMs: 5000, Cmd: "pause"}, {AtMs: 5000, Cmd: "restart"}}; err != nil || !reflect.DeepEqual(a, want) {
		t.Fatalf("got %v, %v; want %v", a, err, want)
	}
	for _, bad := range []string{
		`{"player_actions": [{"at_ms": 1000, "cmd": "full_volume"}]}`,
		`{"player_actions": [{"at_ms": -1, "cmd": "next"}]}`,
		`{"player_actions": [{"at": 1000, "cmd": "next"}]}`,
		`{"player_actions": {"at_ms": 1000, "cmd": "next"}}`,
	} {
		if _, err := loadPlayerActions(write(bad)); err == nil || !strings.Contains(err.Error(), "player_actions") {
			t.Errorf("%s: %v, want an error about player_actions", bad, err)
		}
	}
}

func TestTheFakePlayerSaysWhatItsTimelineDoesOnItsOwn(t *testing.T) {
	if got := describeActions(nil, nil); got != "" {
		t.Errorf("none: %q", got)
	}
	got := describeActions([]fake.Action{{AtMs: 10000, Cmd: "next"}}, []fake.Action{{AtMs: 5000, Cmd: "pause"}, {AtMs: 7000, Cmd: "play"}})
	if want := "through the recorder: next at 10000 ms; in the player: pause at 5000 ms, play at 7000 ms"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}
