//go:build linux

package capture

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/target"
)

// pollInterval bounds how much of a recreated stream is missed before the
// recorder follows it.
const pollInterval = 250 * time.Millisecond

// retryMin and retryMax bound the wait before the recorder starts again.
// It doubles each time the recorder ends by itself with nothing recorded,
// as an old pw-record does at once (#794), so a recorder that cannot work
// is not restarted ten times a second for the whole session (#833).
const (
	retryMin = 100 * time.Millisecond
	retryMax = 5 * time.Second
)

// streamNode is a player's audio output stream as PipeWire or PulseAudio
// describes it.
type streamNode struct {
	key      string // object.serial or sink-input index
	id       int    // PipeWire's object id; the sink-input index on PulseAudio
	driver   int    // node.driver-id: the node whose clock runs the graph, 0 when unknown
	rate     int
	channels int
	running  bool
	// state is the stream's state as the sound server says it, for the
	// capture's health.
	state string
	order int64
}

// PipeWire records the target's output stream with pw-record, found by
// matching pw-dump's stream nodes to the target process. When the player
// recreates its stream (a new item at another rate, a pause that tore the
// stream down) the recorder follows the new node. It records at the rate
// PipeWire's graph runs at, and starts again when that rate changes.
type PipeWire struct {
	// MuteOutput sends the player's stream to a sink nobody hears while it
	// is recorded (player.mute_output): the capture reads the stream itself,
	// so muting the stream would silence the recording too.
	MuteOutput bool
	// ProtectOutput plays the player through a virtual output of Spytify's
	// own while it is recorded (player.protect_output). MuteOutput wins.
	ProtectOutput bool
	cable         *pwCable
	cableTold     bool

	logf    func(format string, args ...any)
	backend procBackend
	clock   graphClock
	// mon follows the graph when the backend can (graphMonitor), nil
	// otherwise; set by Open, before run starts. monLost notes that its end
	// was logged.
	mon     *pwMonitor
	monLost atomic.Bool
	// silenced is the stream sent to the muted sink, if any.
	silenced *streamNode

	frames   chan Chunk
	overruns atomic.Int64
	cancel   context.CancelFunc
	done     chan struct{}
	once     sync.Once

	// What the capture saw, for Health: the stream last looked for, the
	// last error looking for it, the recorder's runs, its last exit status
	// and its last stderr lines.
	mu         sync.Mutex
	monErr     string // why the graph monitor did not start
	found      bool
	node       streamNode
	findErr    string
	runs       int
	recordExit string
	stderr     lineRing
}

type procBackend interface {
	name() string
	find(t target.Target) (streamNode, bool, error)
	record(ctx context.Context, n streamNode, f pcm.Format) *exec.Cmd
	// silence moves the stream to the muted sink, made on first use;
	// unsilence moves it back to the default sink; dropSink removes the
	// muted sink.
	silence(n streamNode) error
	unsilence(n streamNode) error
	dropSink()
}

// mutedSink is the sink a muted player plays into.
const (
	mutedSink        = "spytify-muted"
	mutedDescription = "Spytify (muted)"
)

// NewLinux picks PipeWire when pw-record and pw-dump exist, PulseAudio's
// parec and pactl otherwise.
func NewLinux(logf func(format string, args ...any)) (*PipeWire, error) {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	var b procBackend
	switch {
	case have("pw-record") && have("pw-dump"):
		b = pipewireTools{}
	case have("parec") && have("pactl"):
		b = pulseTools{}
	default:
		return nil, errors.New("neither PipeWire (pw-record, pw-dump) nor PulseAudio (parec, pactl) tools were found")
	}
	return &PipeWire{logf: logf, backend: b, clock: pipewireClock{}, frames: make(chan Chunk, queuedChunks), done: make(chan struct{})}, nil
}

func have(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// Name says which sound server is used.
func (p *PipeWire) Name() string { return p.backend.name() }

func (p *PipeWire) Open(ctx context.Context, t target.Target) (pcm.Format, error) {
	rctx, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	if gm, ok := p.backend.(graphMonitor); ok {
		mon, err := gm.monitor(rctx)
		p.mu.Lock()
		p.mon = mon
		if err != nil {
			p.monErr = err.Error()
			p.logf("capture: %v; looking for the stream every %v instead", err, pollInterval)
		}
		p.mu.Unlock()
	}
	go p.run(rctx, t)
	return pcm.Format{}, nil
}

func (p *PipeWire) Frames() <-chan Chunk { return p.frames }
func (p *PipeWire) Overruns() int64      { return p.overruns.Load() }

// Health says what the capture saw; see Healther.
func (p *PipeWire) Health() map[string]string {
	p.mu.Lock()
	h := map[string]string{
		"capture.backend":    p.backend.name(),
		"capture.node_found": yesNo(p.found),
		"capture.restarts":   strconv.Itoa(max(p.runs-1, 0)),
	}
	if p.found {
		h["capture.node_state"] = p.node.state
		h["capture.node_rate"] = strconv.Itoa(p.node.rate)
		h["capture.node_channels"] = strconv.Itoa(p.node.channels)
	}
	if p.findErr != "" {
		h["capture.dump_error"] = p.findErr
	}
	switch {
	case p.mon != nil && p.mon.err() != nil:
		h["capture.graph_monitor"] = p.mon.err().Error()
	case p.mon != nil:
		h["capture.graph_monitor"] = "running"
	case p.monErr != "":
		h["capture.graph_monitor"] = p.monErr
	}
	if p.recordExit != "" {
		h["capture.record_exit"] = p.recordExit
	}
	p.mu.Unlock()
	if e := p.stderr.String(); e != "" {
		h["capture.stderr"] = e
	}
	return h
}

// looked notes what looking for the stream gave; an error keeps the stream
// found before.
func (p *PipeWire) looked(n streamNode, ok bool, err error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err != nil {
		p.findErr = err.Error()
		return
	}
	p.found, p.node = ok, n
}

// recorded notes how the recorder ended: its exit status, -1 when it was
// stopped.
func (p *PipeWire) recorded(err error) {
	code := "0"
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		code = strconv.Itoa(ee.ExitCode())
	} else if err != nil {
		code = "unknown"
	}
	p.mu.Lock()
	p.recordExit = code
	p.mu.Unlock()
}

func (p *PipeWire) Close() error {
	p.once.Do(func() {
		if p.cancel != nil {
			p.cancel()
			<-p.done
		}
		if p.silenced != nil {
			// The stream may be gone already; the sink goes either way.
			_ = p.backend.unsilence(*p.silenced)
			p.backend.dropSink()
			p.logf("capture: the player plays on the default output again")
		}
		if p.cable != nil {
			p.cable.close()
			p.logf("capture: the virtual output is gone; the player has its own output back")
		}
	})
	return nil
}

// silence sends a newly found stream to the muted sink.
func (p *PipeWire) silence(n streamNode) {
	if p.ProtectOutput && !p.MuteOutput {
		p.protect(n)
		return
	}
	if !p.MuteOutput || (p.silenced != nil && p.silenced.key == n.key) {
		return
	}
	if err := p.backend.silence(n); err != nil {
		p.logf("capture: could not mute the player on this computer: %v", err)
		return
	}
	if p.silenced == nil {
		p.logf("capture: the player plays into %q while it is recorded", mutedDescription)
	}
	p.silenced = &n
}

// protect sends a newly found stream to the virtual output, made on first
// use and again if it ended. The player is recorded without it all the same.
func (p *PipeWire) protect(n streamNode) {
	if p.cable != nil && p.cable.alive() && p.cable.stream == n.id {
		return
	}
	err := errors.New("it needs PipeWire")
	if p.backend.name() == (pipewireTools{}).name() {
		err = nil
		if p.cable == nil || !p.cable.alive() {
			p.cable, err = openCable()
		}
		if err == nil {
			err = p.cable.take(n.id)
		}
	}
	switch {
	case err != nil:
		p.logf("capture: the player stays on its own output: %v", err)
	case !p.cableTold:
		p.logf("capture: the player plays through a virtual output while it is recorded")
		p.cableTold = true
	}
}

// find looks for the target's stream in what the graph monitor read, or
// with a pw-dump of its own when there is no monitor, before it has read
// the graph, and once it has ended.
func (p *PipeWire) find(t target.Target) (streamNode, bool, error) {
	if p.mon != nil {
		if n, ok, usable := p.mon.find(t); usable {
			return n, ok, nil
		}
		if err := p.mon.err(); err != nil && !p.monLost.Swap(true) {
			p.logf("capture: %v; looking for the stream every %v instead", err, pollInterval)
		}
	}
	return p.backend.find(t)
}

// next waits until the stream is to be looked for again: when the graph
// monitor says the graph changed, else after a poll interval. It reports
// false when ctx ends.
func (p *PipeWire) next(ctx context.Context) bool {
	every, changed := pollInterval, (<-chan struct{})(nil)
	if p.mon != nil {
		changed = p.mon.changed
		if p.mon.err() == nil {
			every = monitorPoll
		}
	}
	select {
	case <-ctx.Done():
		return false
	case <-changed:
	case <-time.After(every):
	}
	return true
}

func (p *PipeWire) run(ctx context.Context, t target.Target) {
	defer close(p.done)
	defer close(p.frames)
	waiting := false
	retry := retryMin
	for ctx.Err() == nil {
		node, ok, err := p.find(t)
		p.looked(node, ok, err)
		if err != nil {
			p.logf("capture: %s: %v", p.backend.name(), err)
		}
		if !ok {
			if !waiting {
				p.logf("capture: waiting for an audio stream from %s", t.ProcessName())
				waiting = true
			}
			p.next(ctx)
			continue
		}
		waiting = false
		f, fromStream := p.format(ctx, node)
		p.silence(node)
		switch failed := p.stream(ctx, t, node, f, fromStream); {
		case !failed:
			retry = retryMin
		case retry < retryMax:
			if retry = min(retry*2, retryMax); retry == retryMax {
				p.logf("capture: the recorder keeps ending with nothing recorded; trying again every %v", retryMax)
			}
		}
		sleep(ctx, retry)
	}
}

// format is the format to record a stream in: its channels, at the rate
// recordRate chooses. The rate is chosen before the recording starts, as a
// new rate starts a new file.
func (p *PipeWire) format(ctx context.Context, node streamNode) (pcm.Format, bool) {
	running := 0
	if node.running {
		running = p.clock.running(ctx, node.driver)
	}
	var s clockSettings
	if running == 0 {
		s = p.clock.settings(ctx)
	}
	rate, why, fromStream := recordRate(node.rate, running, s)
	f := pcm.Format{Rate: rate, Channels: node.channels, Sample: pcm.F32LE}
	if f.Channels <= 0 {
		f.Channels = 2
	}
	p.logf("capture: %s stream %s, %d Hz %dch: recording at %d Hz, %s", p.backend.name(), node.key, node.rate, f.Channels, f.Rate, why)
	return f, fromStream
}

// stream records one node until it goes away or is replaced, until the
// graph runs at another rate, or, when the recording takes the stream's
// rate, until the stream changes rate. A stream gets its rate a moment
// after it appears; a recording at the graph's rate goes on through that.
// It reports whether the recorder failed: it did not start, or ended by
// itself before it recorded anything.
func (p *PipeWire) stream(ctx context.Context, t target.Target, node streamNode, f pcm.Format, fromStream bool) (failed bool) {
	sctx, cancel := context.WithCancel(ctx)
	var watchers sync.WaitGroup
	defer watchers.Wait()
	defer cancel()
	p.mu.Lock()
	p.runs++
	p.mu.Unlock()
	cmd := p.backend.record(sctx, node, f)
	// Its stderr is kept for the capture's health only.
	cmd.Stderr = &p.stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		p.logf("capture: %v", err)
		return true
	}
	if err := cmd.Start(); err != nil {
		p.logf("capture: start %s: %v", cmd.Path, err)
		p.mu.Lock()
		p.recordExit = "not started"
		p.mu.Unlock()
		return true
	}
	// driver is the running stream's driver, 0 while the stream is not running.
	var driver atomic.Int64
	if node.running {
		driver.Store(int64(node.driver))
	}
	watchers.Add(2)
	go func() {
		defer watchers.Done()
		for p.next(sctx) {
			now, ok, err := p.find(t)
			p.looked(now, ok, err)
			if err != nil {
				continue
			}
			if !ok || now.key != node.key || (fromStream && now.rate > 0 && now.rate != f.Rate) || (now.channels > 0 && now.channels != f.Channels) {
				cancel()
				return
			}
			if now.running {
				driver.Store(int64(now.driver))
			} else {
				driver.Store(0)
			}
		}
	}()
	// pw-top takes longer than a poll, so the graph's rate has a loop of
	// its own and never delays following a recreated stream. With the graph
	// monitor, it reads the rate after a node changes, at most once per
	// rateInterval, and every monitorRatePoll otherwise (#833), for the
	// driver the graph has then (rateDriver).
	go func() {
		defer watchers.Done()
		every, nodes := rateInterval, (<-chan struct{})(nil)
		if p.mon != nil && p.mon.err() == nil {
			every, nodes = monitorRatePoll, p.mon.nodeChanged
		}
		last := time.Now()
		timer := time.NewTimer(every)
		defer timer.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-nodes:
				timer.Reset(max(rateInterval-time.Since(last), 0))
				continue
			case <-timer.C:
			}
			last = time.Now()
			if r := p.clock.running(sctx, p.rateDriver(t, node, &driver)); r > 0 && r != f.Rate && sctx.Err() == nil {
				p.logf("capture: PipeWire runs at %d Hz now; recording again", r)
				cancel()
				return
			}
			if p.mon != nil && p.mon.err() != nil {
				every, nodes = rateInterval, nil
			}
			timer.Reset(every)
		}
	}()
	chunk := make([]byte, f.FramesFromMs(10)*int64(f.FrameBytes()))
	recorded := false
	for {
		if _, err := io.ReadFull(out, chunk); err != nil {
			break
		}
		recorded = true
		c := Chunk{Data: append([]byte(nil), chunk...), Format: f}
		select {
		case p.frames <- c:
		case <-ctx.Done():
			cancel()
			p.recorded(cmd.Wait())
			return false
		default:
			p.overruns.Add(1)
		}
	}
	// Stopped by a watcher, the recorder did not fail.
	failed = !recorded && sctx.Err() == nil
	cancel()
	p.recorded(cmd.Wait())
	return failed
}

// rateDriver is the driver whose rate a recording of node checks, 0 while
// the stream does not run. With the graph monitor, it is the one in the
// graph read so far: the monitor signals a node change once it has applied
// it, so a reading that follows the signal sees the change. The stream
// watcher's copy can still be from before it, as the watcher wakes on
// another signal: after a driver restart, the reading would ask for the
// suspended stream's driver, 0, and the next one would come only after
// monitorRatePoll. Without the monitor, or once it has ended, it is the
// watcher's copy.
func (p *PipeWire) rateDriver(t target.Target, node streamNode, watched *atomic.Int64) int {
	if p.mon != nil {
		if now, ok, usable := p.mon.find(t); usable {
			if ok && now.key == node.key && now.running {
				return now.driver
			}
			return 0
		}
	}
	return int(watched.Load())
}

type pipewireTools struct{}

func (pipewireTools) name() string { return "pipewire" }

type pwObject struct {
	ID   int    `json:"id"`
	Type string `json:"type"`
	Info struct {
		Props  map[string]any              `json:"props"`
		State  string                      `json:"state"`
		Params map[string][]map[string]any `json:"params"`
	} `json:"info"`
}

func (pipewireTools) find(t target.Target) (streamNode, bool, error) {
	out, err := proc.Command("pw-dump", "--no-colors").Output()
	if err != nil {
		return streamNode{}, false, fmt.Errorf("pw-dump: %w", err)
	}
	return findPipeWireNode(out, t)
}

// findPipeWireNode picks the target's newest running output stream from a
// pw-dump document. Process properties live on the client object, which
// the node points to with client.id.
func findPipeWireNode(dump []byte, t target.Target) (streamNode, bool, error) {
	var objs []pwObject
	if err := json.Unmarshal(dump, &objs); err != nil {
		return streamNode{}, false, fmt.Errorf("pw-dump output: %w", err)
	}
	n, ok := pickPipeWireNode(objs, t)
	return n, ok, nil
}

// pickPipeWireNode is findPipeWireNode on objects already read.
func pickPipeWireNode(objs []pwObject, t target.Target) (streamNode, bool) {
	clients := map[int]map[string]any{}
	for _, o := range objs {
		if o.Type == "PipeWire:Interface:Client" {
			clients[o.ID] = o.Info.Props
		}
	}
	var best streamNode
	found := false
	for _, o := range objs {
		props := o.Info.Props
		if o.Type != "PipeWire:Interface:Node" || str(props["media.class"]) != "Stream/Output/Audio" {
			continue
		}
		client := clients[num(props["client.id"])]
		names := []string{str(client["application.process.binary"]), str(client["application.name"]), str(props["application.process.binary"]), str(props["application.name"]), str(props["node.name"])}
		match := false
		for _, n := range names {
			if t.Matches(n) {
				match = true
				break
			}
		}
		if !match {
			pid := num(client["application.process.id"])
			if pid == 0 {
				pid = num(props["application.process.id"])
			}
			match = pid > 0 && t.MatchesTree(pid)
		}
		if !match {
			continue
		}
		n := streamNode{key: strconv.Itoa(num(props["object.serial"])), id: o.ID, driver: num(props["node.driver-id"]), running: o.Info.State == "running", state: o.Info.State, order: int64(num(props["object.serial"]))}
		if formats := o.Info.Params["Format"]; len(formats) > 0 {
			n.rate = num(formats[0]["rate"])
			n.channels = num(formats[0]["channels"])
		}
		if !found || (n.running && !best.running) || (n.running == best.running && n.order > best.order) {
			best, found = n, true
		}
	}
	return best, found
}

// record records the stream. When the stream goes away, the session manager
// would move the recording to the default source, the output's monitor,
// until the next poll: it would record whatever else plays there, and keep
// the graph running at its rate, so that the player's next stream, at
// another rate, would be converted to it. node.dont-reconnect leaves the
// recording unlinked instead.
func (pipewireTools) record(ctx context.Context, n streamNode, f pcm.Format) *exec.Cmd {
	args := []string{"--target", n.key}
	if rawOption() {
		args = append(args, "--raw")
	}
	return proc.CommandContext(ctx, "pw-record", append(args,
		"--rate", strconv.Itoa(f.Rate),
		"--channels", strconv.Itoa(f.Channels),
		"--format", "f32",
		"--latency", "100ms",
		"-P", "{ node.name = spytify-capture node.description = \"Spytify capture\" node.dont-reconnect = true }",
		"-")...)
}

// rawOption reports whether pw-record takes --raw, as its help lists it.
// Up to PipeWire 1.2 it refuses the option, and "-" alone writes raw
// samples to stdout; from 1.4 "-" alone writes a sound file, header first.
// It is asked at each recording, so a PipeWire updated while spytifyd runs
// is followed.
func rawOption() bool {
	cmd := proc.Command("pw-record", "--help")
	cmd.Env = append(os.Environ(), "LC_ALL=C")
	out, _ := cmd.Output()
	return bytes.Contains(out, []byte("--raw"))
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

func num(v any) int {
	switch n := v.(type) {
	case float64:
		return int(n)
	case string:
		i, _ := strconv.Atoi(n)
		return i
	}
	return 0
}

func (pipewireTools) silence(n streamNode) error {
	if _, ok := pipewireNodeID(mutedSink); !ok {
		props := "{ factory.name=support.null-audio-sink node.name=" + mutedSink + " node.description=\"" + mutedDescription + "\"" +
			" media.class=Audio/Sink object.linger=true audio.position=[ FL FR ] priority.session=1 priority.driver=1 }"
		if out, err := proc.Command("pw-cli", "create-node", "adapter", props).CombinedOutput(); err != nil {
			return fmt.Errorf("pw-cli create-node: %v %s", err, out)
		}
		// The policy routes to a sink once it is in the graph.
		deadline := time.Now().Add(3 * time.Second)
		for {
			if _, ok := pipewireNodeID(mutedSink); ok {
				break
			}
			if time.Now().After(deadline) {
				return errors.New("the muted sink did not appear")
			}
			time.Sleep(100 * time.Millisecond)
		}
	}
	if out, err := proc.Command("pw-metadata", strconv.Itoa(n.id), "target.object", mutedSink).CombinedOutput(); err != nil {
		return fmt.Errorf("pw-metadata: %v %s", err, out)
	}
	return nil
}

func (pipewireTools) unsilence(n streamNode) error {
	return proc.Command("pw-metadata", "-d", strconv.Itoa(n.id), "target.object").Run()
}

func (pipewireTools) dropSink() {
	if id, ok := pipewireNodeID(mutedSink); ok {
		_ = proc.Command("pw-cli", "destroy", strconv.Itoa(id)).Run()
	}
}

// pipewireNodeID finds a node by its node.name.
func pipewireNodeID(name string) (int, bool) {
	out, err := proc.Command("pw-dump").Output()
	if err != nil {
		return 0, false
	}
	var objs []pwObject
	if json.Unmarshal(out, &objs) != nil {
		return 0, false
	}
	for _, o := range objs {
		if o.Type == "PipeWire:Interface:Node" && str(o.Info.Props["node.name"]) == name {
			return o.ID, true
		}
	}
	return 0, false
}
