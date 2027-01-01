package telemetry

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/getsentry/sentry-go"

	"github.com/spytify/spytify/internal/telemetry/fakesentry"
)

// Every event from a scope carries the scope's own breadcrumbs: scrubbing
// one event scrubs copies, and leaves the breadcrumbs it was given as they
// were, for the events sent beside it.
func TestScrubbingAnEventLeavesItsBreadcrumbsAlone(t *testing.T) {
	c := New(Options{DSN: "http://public@127.0.0.1:1/1"})
	home, _ := os.UserHomeDir()
	if home == "" {
		t.Skip("no home folder to scrub")
	}
	where := filepath.Join(home, "Music")
	shared := &sentry.Breadcrumb{Category: "track", Message: "saved in " + where, Data: map[string]any{"where": where, "n": 1}}
	ev := c.beforeSend(&sentry.Event{Breadcrumbs: []*sentry.Breadcrumb{shared}}, nil)
	if ev == nil || len(ev.Breadcrumbs) != 1 {
		t.Fatalf("event %+v, want one breadcrumb", ev)
	}
	sent := ev.Breadcrumbs[0]
	if strings.Contains(sent.Message, home) || strings.Contains(fmt.Sprint(sent.Data["where"]), home) {
		t.Errorf("breadcrumb sent %q %v, with the home folder", sent.Message, sent.Data)
	}
	if sent.Category != "track" || sent.Data["n"] != 1 {
		t.Errorf("breadcrumb sent %+v, want the category and the other data kept", sent)
	}
	if shared.Message != "saved in "+where || shared.Data["where"] != where {
		t.Errorf("the breadcrumb given was written: %q %v", shared.Message, shared.Data)
	}
}

// Two reports sent at once, each from its own goroutine, both leave with
// every breadcrumb scrubbed, and the app does not stop on "concurrent map
// writes" (a fatal error that no recover catches).
func TestTwoReportsAtOnce(t *testing.T) {
	srv := fakesentry.New(t)
	c := newClient(t, srv, Options{ProblemSampleRate: 1})
	c.SetEnabled(true)
	home, _ := os.UserHomeDir()
	for i := range 30 {
		c.Breadcrumb("track", "saved", map[string]any{"format": "flac", "n": fmt.Sprint(i), "where": filepath.Join(home, "Music")})
	}
	var wg sync.WaitGroup
	for i := range 2 {
		wg.Go(func() { c.ProblemWith(fmt.Sprintf("reason_%d", i), "detail", nil) })
	}
	wg.Wait()
	c.Flush(5 * time.Second)

	for _, item := range srv.Wait(t, "event", 2) {
		ev := item.JSON()
		crumbs, _ := ev["breadcrumbs"].([]any)
		if len(crumbs) != 30 {
			t.Errorf("%s: %d breadcrumbs, want 30", ev["message"], len(crumbs))
		}
		for _, b := range crumbs {
			data, _ := b.(map[string]any)["data"].(map[string]any)
			if data["format"] != "flac" {
				t.Errorf("%s: breadcrumb data %v", ev["message"], data)
			}
			if where, _ := data["where"].(string); home != "" && strings.Contains(where, home) {
				t.Errorf("%s: where = %q left with the home folder", ev["message"], where)
			}
		}
	}
}
