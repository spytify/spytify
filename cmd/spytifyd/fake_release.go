//go:build release

package main

import (
	"github.com/spytify/spytify/internal/core"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// fakeOpts are nothing in a build with -tags release, as the scripts that
// build the download make it: no --fake or --fake-realtime, which it
// refuses as flags it does not know, and none of internal/fake (fake.go).
type fakeOpts struct{}

func fakeFlags() *fakeOpts { return &fakeOpts{} }

func (*fakeOpts) load(*target.Env, setFlags) (func(target.Target) (target.Process, bool), error) {
	return nil, nil
}

func (*fakeOpts) backends(func(string, ...any), func(proto.PlayerCmd) error) core.Backends {
	return nil
}
