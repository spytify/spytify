//go:build !release

package main

import (
	"flag"
	"os"

	"github.com/spytify/spytify/internal/core"
	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/platform"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// fakeOpts are --fake and --fake-realtime: a timeline played by a scripted
// player inside the recorder instead of a real one, for the tests and a
// run from source. The scripts that build the download leave them out, and
// with them the whole of internal/fake: they build with -tags release
// (fake_release.go).
type fakeOpts struct {
	path     *string
	realtime *bool
	tl       *fake.Timeline
}

func fakeFlags() *fakeOpts {
	return &fakeOpts{
		path:     flag.String("fake", "", "play this timeline file through the fake player instead of a real one"),
		realtime: flag.Bool("fake-realtime", false, "pace the fake player in real time"),
	}
}

// load reads the timeline of --fake, if given, and returns how the
// recorder finds its player: in its own process. The timeline's settings
// go to overrides, under those of --set.
func (f *fakeOpts) load(env *target.Env, overrides setFlags) (func(target.Target) (target.Process, bool), error) {
	if *f.path == "" {
		return nil, nil
	}
	tl, err := fake.Load(*f.path)
	if err != nil {
		return nil, err
	}
	f.tl = tl
	if len(env.Target.ProcessNames) == 0 {
		env.Target.ProcessNames = []string{"fakeplayer"}
	}
	for k, v := range tl.Settings {
		if _, set := overrides[k]; !set {
			overrides[k] = v
		}
	}
	return func(target.Target) (target.Process, bool) {
		return target.Process{PID: os.Getpid(), Name: "fakeplayer"}, true
	}, nil
}

// backends play the timeline load read, or are nil without --fake. The
// timeline's actions go to control, as a client's player.control, as in
// the scenario tests.
func (f *fakeOpts) backends(logf func(string, ...any), control func(proto.PlayerCmd) error) core.Backends {
	if f.tl == nil {
		return nil
	}
	return platform.Fake{Timeline: f.tl, Realtime: *f.realtime, Logf: logf, Control: control}
}
