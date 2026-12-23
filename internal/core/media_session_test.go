package core

import (
	"context"
	"errors"
	"maps"
	"strings"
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

// refusingNP is a player watch whose commands fail with err.
type refusingNP struct {
	meta.NowPlaying
	err error
}

func (r refusingNP) Control(proto.PlayerCmd) error { return r.err }

// A player command with no media session to send it to answers
// CodeNoMediaSession, its Data saying why: a session with no app id (#965)
// names no setting, whichever player it is.
func TestAPlayerCommandWithNoSessionSaysWhy(t *testing.T) {
	for _, c := range []struct {
		err  error
		data any
	}{
		{meta.ErrNoMediaSession, nil},
		{meta.ErrNoAppID, proto.NoAppID},
	} {
		core, _ := newTestCore(t, true)
		core.mu.Lock()
		core.np = refusingNP{err: c.err}
		core.mu.Unlock()
		err := core.Control(proto.CmdRestart)
		perr, ok := errors.AsType[*proto.Error](err)
		if !ok || perr.Code != proto.CodeNoMediaSession || perr.Data != c.data {
			t.Errorf("%v: %#v", c.err, err)
		}
	}
}

// A missing session while Windows lists one with no app id goes to the
// window marked NoAppID, and says so in the log, rather than that the
// player publishes none (#965).
func TestASessionWithNoAppIDIsToldApart(t *testing.T) {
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
	s.onMeta(context.Background(), meta.Event{Kind: meta.NoMediaSession, PositionMs: -1, NoAppID: true, Facts: map[string]string{"smtc.sessions": "(no app id)"}})
	if len(got) != 1 || !got[0].NoAppID || !strings.Contains(got[0].Msg, "no app id") || strings.Contains(got[0].Msg, "publishes no") {
		t.Fatalf("warnings %+v", got)
	}
}
