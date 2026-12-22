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
// session comes (#960).
func TestAMissingMediaSessionIsAWarning(t *testing.T) {
	r := bareRig(t, nil, endOnStop)
	s := r.s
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
}
