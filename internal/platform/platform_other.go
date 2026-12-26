//go:build !linux && !darwin && !windows

package platform

import (
	"runtime"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// New fails: the alpha records on Linux only; macOS and Windows backends
// are milestone M5. spytifyd --fake, in a build without -tags release,
// works everywhere.
func (b Backends) New(target.Target) (capture.Capture, meta.NowPlaying, error) {
	return nil, nil, capture.ErrUnsupported
}

func (b Backends) Probe(target.Target) []proto.Check {
	return []proto.Check{
		{ID: proto.CheckNoCapture, Name: "capture", OK: false, Detail: "no " + runtime.GOOS + " capture backend in the alpha (Linux only)", Args: []string{runtime.GOOS}},
	}
}
