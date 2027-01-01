// Command fakeplayer plays a timeline through the OS as a real player would,
// so a recorder records it instead of a real player:
//
//   - Linux: audio through PipeWire (pw-play) and now-playing through MPRIS
//     on the session bus, under the name of its own binary. CI records it.
//   - Windows: audio through WASAPI to an output device, where the capture
//     helper records it by process loopback and the Volume Mixer shows it,
//     and now-playing through a media session that obeys its buttons, both
//     under the name of its own binary. The session is told what plays as
//     the player tells it, or as the timeline's "media_session" block says
//     (internal/fake/mediasession.go). It plays with no output for a while
//     as the timeline's "audio_output" block says (outage.go). An item's
//     stall_ms plays zeros while its session moves on: only the in-recorder
//     player holds its session at 0:00 meanwhile.
//
// With --recorder, it sends the timeline's actions through the recorder as
// a client would, and on every OS it does the timeline's "player_actions"
// as the user in its window (actions.go).
//
// macOS has its own, macos/fakeplayer.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spytify/spytify/internal/fake"
	"github.com/spytify/spytify/internal/meta"
)

// options are the command line's.
type options struct {
	// name is the MPRIS name and the stream's application name (Linux).
	name string
	// device picks the output by part of its name (Windows); empty is the
	// default output.
	device     string
	startDelay time.Duration
	leadIn     time.Duration
	// recorder is the socket of the recorder that the timeline's actions
	// are sent through; empty sends none.
	recorder string
	// timeline is the timeline file's path.
	timeline string
}

func main() {
	var o options
	flag.StringVar(&o.name, "name", strings.TrimSuffix(filepath.Base(os.Args[0]), ".exe"), "Linux: MPRIS name (org.mpris.MediaPlayer2.<name>) and stream application name")
	flag.StringVar(&o.device, "device", "", "Windows: play to the output whose name holds this, such as \"CABLE Input\" (default: the default output)")
	flag.DurationVar(&o.startDelay, "start-delay", 2*time.Second, "time on the bus, stopped, before playing")
	flag.DurationVar(&o.leadIn, "lead-in", 2*time.Second, "minimum silence before the first item, so a recorder can attach to the stream")
	flag.StringVar(&o.recorder, "recorder", "", "send the timeline's actions as player.control through the recorder on this socket (or tcp://host:port), each when its moment is heard")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "usage: %s [flags] timeline.json\n", os.Args[0])
		flag.PrintDefaults()
	}
	flag.Parse()
	if flag.NArg() != 1 {
		flag.Usage()
		os.Exit(2)
	}
	if err := run(o, flag.Arg(0)); err != nil {
		fmt.Fprintln(os.Stderr, "fakeplayer:", err)
		os.Exit(1)
	}
}

// output is where the player plays: the OS's audio and its now-playing.
type output interface {
	fake.Sink
	// Close ends the output once the player is done, or did not start.
	Close()
}

func run(o options, path string) error {
	tl, err := fake.Load(path)
	if err != nil {
		return err
	}
	var added int64
	if ms := o.leadIn.Milliseconds(); tl.LeadInMs < ms {
		added, tl.LeadInMs = ms-tl.LeadInMs, ms
	}
	inPlayer, err := loadPlayerActions(path)
	if err != nil {
		return err
	}
	p, err := fake.NewPlayer(tl, true)
	if err != nil {
		return err
	}
	p.Lead = outputLead
	o.timeline = path
	out, err := openOutput(o, p)
	if err != nil {
		return err
	}
	if s := describeActions(tl.Actions, inPlayer); s != "" {
		fmt.Println("fakeplayer: actions", s)
	}
	actInPlayer(p, inPlayer, added)
	sent := sendActions(p, tl.Actions, added, o.recorder)
	defer sent()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
		out.Close()
		return nil
	case <-time.After(o.startDelay):
	}
	err = p.Run(ctx, out)
	out.Close()
	if err == context.Canceled {
		return nil
	}
	return err
}

// outputLead is how far audio is written ahead of the wall clock, so the
// output never runs dry; now-playing updates are delayed by the same
// amount so they still describe what is being heard.
const outputLead = 300 * time.Millisecond

type timedEvent struct {
	at time.Time
	ev meta.Event
}

// delayed hands each event to publish outputLead after the player made it.
type delayed struct {
	publish func(meta.Event)
	events  chan timedEvent
	done    chan struct{}
}

func newDelayed(publish func(meta.Event)) *delayed {
	d := &delayed{publish: publish, events: make(chan timedEvent, 256), done: make(chan struct{})}
	go func() {
		defer close(d.done)
		for te := range d.events {
			time.Sleep(time.Until(te.at))
			d.publish(te.ev)
		}
	}()
	return d
}

func (d *delayed) Event(ctx context.Context, e meta.Event) error {
	d.events <- timedEvent{at: time.Now().Add(outputLead), ev: e}
	return nil
}

// close publishes the events still due, then returns.
func (d *delayed) close() {
	close(d.events)
	<-d.done
}
