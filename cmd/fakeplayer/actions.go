package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spytify/spytify/internal/bus"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/pkg/proto"
)

// A timeline's "actions" are what a test asks of the recorder: a client's
// player.control, at a moment of the stream (internal/fake). With
// --recorder, this program sends each one through the recorder when that
// moment is heard, so the command comes back the whole way: the recorder,
// the OS's media controls, then this player. Its "player_actions", which
// this program alone reads, are the user acting in the player's own
// window: the player does each at its moment, and tells it as any change.
//
// A moment counts the lead-in, as in the timeline: a lead-in this program
// makes longer moves the moments with it, so each stays where the
// timeline puts it among the items. A paused stream does not move: a
// moment after a pause comes that much later.

// actionWait is how long a command sent through the recorder may take.
const actionWait = 5 * time.Second

// sendActions sends actions through the recorder at addr, each outputLead
// after the stream reaches its moment, when it is heard. With no addr, it
// prints each one it does not send. The returned wait returns once the
// actions the stream reached are sent: call it once the player is done.
func sendActions(p *fake.Player, actions []fake.Action, leadInAddedMs int64, addr string) (wait func()) {
	type timed struct {
		at time.Time
		a  fake.Action
	}
	due := make(chan timed, len(actions))
	done := make(chan struct{})
	go func() {
		defer close(done)
		for d := range due {
			time.Sleep(time.Until(d.at))
			fmt.Println(sendAction(addr, d.a))
		}
	}()
	for _, a := range actions {
		p.At(a.AtMs+leadInAddedMs, func() { due <- timed{time.Now().Add(outputLead), a} })
	}
	return func() {
		close(due)
		<-done
	}
}

// sendAction sends a's command through the recorder at addr, as
// spytify-cli control does, and says what came of it.
func sendAction(addr string, a fake.Action) string {
	at := time.Now().Format("15:04:05.000")
	what := fmt.Sprintf("player.control %s at %d ms", a.Cmd, a.AtMs)
	if addr == "" {
		return fmt.Sprintf("%s fakeplayer: timeline: %s, not sent: no --recorder", at, what)
	}
	ctx, cancel := context.WithTimeout(context.Background(), actionWait)
	defer cancel()
	c, err := bus.Dial(ctx, addr)
	if err == nil {
		_, err = c.Do(ctx, proto.MethodPlayerControl, proto.PlayerControlParams{Cmd: proto.PlayerCmd(a.Cmd)})
		c.Close()
	}
	if err != nil {
		return fmt.Sprintf("%s fakeplayer: timeline: %s, through the recorder: %v", at, what, err)
	}
	return fmt.Sprintf("%s fakeplayer: timeline: %s, sent through the recorder", at, what)
}

// playerCmds are what the user can do in the player's window.
var playerCmds = []string{"play", "pause", "playpause", "next", "previous", "restart"}

// loadPlayerActions reads the "player_actions" of the timeline at path.
func loadPlayerActions(path string) ([]fake.Action, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var tl struct {
		PlayerActions json.RawMessage `json:"player_actions"`
	}
	if err := json.Unmarshal(data, &tl); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if tl.PlayerActions == nil {
		return nil, nil
	}
	var actions []fake.Action
	dec := json.NewDecoder(bytes.NewReader(tl.PlayerActions))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&actions); err != nil {
		return nil, fmt.Errorf("%s: player_actions: %w", path, err)
	}
	for _, a := range actions {
		if !slices.Contains(playerCmds, a.Cmd) {
			return nil, fmt.Errorf("%s: player_actions: %q is none of %s", path, a.Cmd, strings.Join(playerCmds, ", "))
		}
		if a.AtMs < 0 {
			return nil, fmt.Errorf("%s: player_actions: at_ms %d is negative", path, a.AtMs)
		}
	}
	return actions, nil
}

// actInPlayer makes the player do each of actions at its moment, as the
// user in its window, and prints it when it is heard.
func actInPlayer(p *fake.Player, actions []fake.Action, leadInAddedMs int64) {
	for _, a := range actions {
		p.At(a.AtMs+leadInAddedMs, func() {
			line := fmt.Sprintf("fakeplayer: %s in the player at %d ms", a.Cmd, a.AtMs)
			if err := p.Control(a.Cmd); err != nil {
				line += ": " + err.Error()
			}
			time.AfterFunc(outputLead, func() { fmt.Println(time.Now().Format("15:04:05.000"), line) })
		})
	}
}

// describeActions says what a timeline does on its own, from the
// recorder's side and in the player.
func describeActions(recorder, player []fake.Action) string {
	list := func(actions []fake.Action) string {
		var s []string
		for _, a := range actions {
			s = append(s, fmt.Sprintf("%s at %d ms", a.Cmd, a.AtMs))
		}
		return strings.Join(s, ", ")
	}
	var s []string
	if len(recorder) > 0 {
		s = append(s, "through the recorder: "+list(recorder))
	}
	if len(player) > 0 {
		s = append(s, "in the player: "+list(player))
	}
	return strings.Join(s, "; ")
}
