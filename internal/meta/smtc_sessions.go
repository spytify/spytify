package meta

import (
	"slices"
	"strings"

	"github.com/spytify/spytify/internal/target"
)

// SMTCAnswers says whether Windows' media session API answers: without
// it, nothing tells what plays.
func SMTCAnswers() error {
	api, err := openSMTC()
	if err != nil {
		return err
	}
	return api.answers()
}

// SMTCSessionOf says whether the player t names has a media session, with
// the app ids of the sessions there are. A player can run without one: it
// then tells Windows nothing of what it plays (#960).
func SMTCSessionOf(t target.Target) (bool, []string, error) {
	api, err := openSMTC()
	if err != nil {
		return false, nil, err
	}
	apps, err := api.apps()
	if err != nil {
		return false, nil, err
	}
	var m SMTC
	m.Target(t)
	names := m.current()
	return slices.ContainsFunc(apps, func(id string) bool { return sessionOf(id, names) }), apps, nil
}

// sessionOf says whether the session of app id is the player's: its app
// id, which holds the executable or package name, contains one of names.
func sessionOf(id string, names []string) bool {
	id = strings.ToLower(id)
	for _, name := range names {
		if name != "" && strings.Contains(id, name) {
			return true
		}
	}
	return false
}

// NoAppID says whether Windows lists a media session with no app id among
// the app ids of the sessions there are: no player's name can be found in
// it, so the player's own session may be that one (#965).
func NoAppID(apps []string) bool {
	return slices.ContainsFunc(apps, func(id string) bool { return strings.TrimSpace(id) == "" })
}

// SessionsText lists the app ids of the sessions there are, for the log and
// the checks: "none" without any, "(no app id)" for a session with none.
func SessionsText(apps []string) string {
	if len(apps) == 0 {
		return "none"
	}
	out := make([]string, len(apps))
	for i, id := range apps {
		if out[i] = id; strings.TrimSpace(id) == "" {
			out[i] = "(no app id)"
		}
	}
	return strings.Join(out, ", ")
}
