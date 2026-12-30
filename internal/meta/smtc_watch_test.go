package meta

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// flipSMTC is a session that names another title at each read, and counts
// its reads.
type flipSMTC struct {
	mu    sync.Mutex
	reads int
}

func (f *flipSMTC) session([]string) (*smtcSession, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	title := map[bool]string{true: "Song A", false: "Song B"}[f.reads%2 == 1]
	return &smtcSession{Status: "playing", Position: time.Second, Length: 3 * time.Minute, Title: title, Artist: "Artist"}, nil
}

func (f *flipSMTC) control([]string, proto.PlayerCmd) error { return nil }
func (f *flipSMTC) answers() error                          { return nil }
func (f *flipSMTC) apps() ([]string, error)                 { return nil, nil }

func (f *flipSMTC) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

// waitUntil waits up to 10 s for ok.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	timeout := time.After(10 * time.Second)
	for !ok() {
		select {
		case <-timeout:
			t.Fatalf("waited 10 s for %s", what)
		case <-time.After(time.Millisecond):
		}
	}
}

// The watch reads the session at its interval, every 250 ms unless told;
// without the media session API it does not start.
func TestTheMediaSessionWatchInterval(t *testing.T) {
	noSMTC(t, errors.New("Class not registered"))
	if _, err := NewSMTC().Watch(context.Background(), target.Target{ProcessNames: []string{"Player.exe"}}); err == nil || err.Error() != "Class not registered" {
		t.Fatalf("no API: %v", err)
	}

	for _, c := range []struct {
		interval time.Duration
		reads    int
		within   time.Duration
	}{
		{time.Millisecond, 20, 2 * time.Second},
		{0, 2, 0},
		{-time.Second, 2, 0},
	} {
		api := &flipSMTC{}
		old := openSMTC
		openSMTC = func() (smtcAPI, error) { return api, nil }
		m := NewSMTC()
		m.Interval = c.interval
		ctx, cancel := context.WithCancel(context.Background())
		events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			for {
				select {
				case <-events:
				case <-ctx.Done():
					return
				}
			}
		}()
		start := time.Now()
		waitUntil(t, "the reads", func() bool { return api.count() >= c.reads })
		took := time.Since(start)
		cancel()
		openSMTC = old
		if c.within > 0 && took > c.within {
			t.Errorf("interval %v: %d reads took %v", c.interval, c.reads, took)
		}
		// The second read comes 250 ms after the first: give the clock
		// 50 ms of slack.
		if c.within == 0 && took < 200*time.Millisecond {
			t.Errorf("interval %v: %d reads in %v, want one each 250 ms", c.interval, c.reads, took)
		}
	}
}

// A watch whose reader stops reading ends with its context while it waits
// to send, and reads no more.
func TestTheMediaSessionWatchEndsUnread(t *testing.T) {
	api := &flipSMTC{}
	old := openSMTC
	openSMTC = func() (smtcAPI, error) { return api, nil }
	t.Cleanup(func() { openSMTC = old })
	m := NewSMTC()
	m.Interval = time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events, err := m.Watch(ctx, target.Target{ProcessNames: []string{"Player.exe"}})
	if err != nil {
		t.Fatal(err)
	}
	// The first read gives the title and the status, each next one a
	// title: the 64th read is the first that cannot be sent.
	waitUntil(t, "64 reads", func() bool { return api.count() >= cap(events) })
	if n := len(events); n != cap(events) {
		t.Fatalf("%d events unread, want %d", n, cap(events))
	}
	cancel()
	time.Sleep(100 * time.Millisecond)
	if n := api.count(); n != cap(events) {
		t.Fatalf("%d reads, want the watch ended at %d", n, cap(events))
	}
}
