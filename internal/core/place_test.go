package core

import (
	"os"
	"strings"
	"testing"

	"github.com/spytify/spytify/pkg/proto"
)

// The output check says where the folder is and why it failed, never
// its path, and the log says it too.
func TestTheOutputCheckSaysWhereTheFolderIs(t *testing.T) {
	tl := loadTimeline(t, "basic")
	s := newScenario(t, tl, nil)
	facts := func() map[string]string {
		for _, c := range s.core.Info().Checks {
			if c.ID == proto.CheckOutputWritable {
				return c.Facts
			}
		}
		t.Fatal("no output check")
		return nil
	}
	if f := facts(); f["output.exists"] != "yes" || f["output.default"] != "no" || f["output.errno"] != "" {
		t.Errorf("facts of a folder written to: %v", f)
	}
	if err := os.RemoveAll(s.out); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(s.out, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	f := facts()
	if f["output.exists"] != "no" || f["output.op"] != "mkdir" || f["output.errno"] == "" {
		t.Errorf("facts of a folder that cannot be made: %v", f)
	}
	for k, v := range f {
		if strings.Contains(v, s.out) {
			t.Errorf("%s holds the path: %q", k, v)
		}
	}
	if log := s.logs.String(); !strings.Contains(log, "output folder not writable") || !strings.Contains(log, "output.errno="+f["output.errno"]) {
		t.Errorf("log %q, want the failure and its facts", log)
	}
}

func TestTheDefaultFolderIsToldApart(t *testing.T) {
	if f := outputFacts(t.TempDir(), nil, true); f["output.default"] != "yes" {
		t.Errorf("default %q", f["output.default"])
	}
}

func TestFactsInTheLog(t *testing.T) {
	got := formatFacts(map[string]string{"output.drive": "fixed", "output.cloud": "Google Drive", "output.fs": ""})
	if want := `output.cloud="Google Drive" output.drive=fixed output.fs=""`; got != want {
		t.Errorf("%s, want %s", got, want)
	}
}

func oneOf(t *testing.T, facts map[string]string, key string, want ...string) {
	t.Helper()
	for _, w := range want {
		if facts[key] == w {
			return
		}
	}
	t.Errorf("%s %q, want one of %v", key, facts[key], want)
}
