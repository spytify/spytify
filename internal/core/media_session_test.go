package core

import (
	"context"
	"maps"
	"testing"

	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/pkg/proto"
)

// A player with no media session, as the player watch reports it, goes to
// the window as a warning with the sessions there are, withdrawn once its
// session comes (#960). It says whether the player is the one builds record
// by default, whose setting the window names.
func TestAMissingMediaSessionIsAWarning(t *testing.T) {
	for _, def := range []bool{true, false} {
		r := bareRig(t, nil, endOnStop)
		s := r.s
		s.deps.defaultPlayer = def
		var got []proto.ErrorEvent
		emit := s.deps.emit
		s.deps.emit = func(method string, payload any) {
			if e, ok := payload.(proto.ErrorEvent); ok && e.Code == proto.ErrorNoMediaSession {
				got = append(got, e)
			}
			emit(method, payload)
		}
		facts := map[string]string{"smtc.sessions": "Browser.App"}
		s.onMeta(context.Background(), meta.Event{Kind: meta.NoMediaSession, PositionMs: -1, Facts: facts})
		s.onMeta(context.Background(), meta.Event{Kind: meta.MediaSessionFound, PositionMs: -1})
		if len(got) != 2 || got[0].Msg == "" || !maps.Equal(got[0].Facts, facts) || got[1].Msg != "" {
			t.Fatalf("warnings %+v, want one said with the sessions, then one withdrawn", got)
		}
		if got[0].DefaultPlayer != def {
			t.Errorf("default player %v: the warning says %v", def, got[0].DefaultPlayer)
		}
	}
}
