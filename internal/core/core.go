// Package core is the spytify daemon: it owns the recording session, the
// settings and the player connection, and answers the bus actions.
package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/proc"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/target"
	"github.com/spytify/spytify/pkg/proto"
)

// Backends creates the capture and metadata backends for a session.
type Backends interface {
	New(t target.Target) (capture.Capture, meta.NowPlaying, error)
	// Probe lists what the platform backends need to record t, for
	// core.info.
	Probe(t target.Target) []proto.Check
}

// Options configure a Core.
type Options struct {
	Env      target.Env
	Store    *settings.Store
	Log      *Logger
	Backends Backends
	// FindProcess reports whether the target runs; tests replace it.
	FindProcess func(target.Target) (target.Process, bool)
	// Crashed summarises the previous run's crash, shown in core.info.
	Crashed string
	// KeepAwake keeps the computer from sleeping by itself until release is
	// called (awake.Hold), for each session that starts with
	// recorder.keep_awake on; nil lets it sleep, as for the fake player.
	KeepAwake func() (release func(), err error)
}

const recentEvents = 200

// Core is the daemon state behind the bus.
type Core struct {
	crashed  string
	env      target.Env
	store    *settings.Store
	log      *Logger
	backends Backends
	find     func(target.Target) (target.Process, bool)
	// alive reports whether the known pid is still the target's, for the
	// real lookup only (target.Running); nil, the watch lists every time.
	alive func(target.Target, int) bool
	// keepAwake is Options.KeepAwake.
	keepAwake func() (release func(), err error)

	ffmpeg *encode.FFmpeg
	ffErr  error

	emitMu    sync.Mutex
	broadcast func(method string, payload any)
	recent    []proto.Event
	// encoding is the last track.encoding of each take on its way to its
	// file, which events.recent ends with: twice a second, they would push
	// the track events out of recent.
	encoding []proto.Event
	encodeOf []string

	// keep holds the last take cut short, across sessions.
	keep *keeper
	// silent holds what was known when the capture heard only silence as
	// the player played, across sessions until it hears sound: the player
	// heard check fails with it. nil while it hears sound.
	silent atomic.Pointer[map[string]string]
	// wakes is when the computer last woke from sleep: a capture may hear
	// nothing after it.
	wakes wakes
	// playlist is the last session's, which keeps following the core's
	// events until the next session starts.
	playlist atomic.Pointer[playlist]
	// saving are the playlists of the sessions whose takes are still on
	// their way to their files, kept ones included: each follows them after
	// the next session began. A count of what each waits for.
	savingMu sync.Mutex
	saving   map[*playlist]int
	// names are the playlist files the core's playlists took.
	names playlistNames

	// fin turns takes into files, one ffmpeg at a time, for every session
	// and track.keep: a take goes on to its file after its session ended.
	fin *finisher

	mu   sync.Mutex
	sess *Session
	// starting is set while StartSession opens the player, until sess is
	// set or the start failed: a start meanwhile is refused.
	starting bool
	np       meta.NowPlaying
	done     chan struct{}
	timer    *time.Timer
	running  bool
	pid      int
	// output is the output device the player plays to, while a session's
	// capture says it.
	output   *proto.PlayerOutput
	shutdown func()
	// targetMu keeps target.state events in the order of the changes
	// they say: the last one sent says the target as it is.
	targetMu sync.Mutex

	// endingWait is how long a start waits for the last session, once it
	// said idle, to close its capture and give its place up.
	endingWait time.Duration
}

// New builds a core; ffmpeg is located now and reported by core.info.
func New(o Options) *Core {
	c := &Core{
		env:      o.Env,
		store:    o.Store,
		log:      o.Log,
		backends: o.Backends,
		find:     o.FindProcess,
		crashed:  o.Crashed,

		keepAwake: o.KeepAwake,
	}
	if c.find == nil {
		c.find, c.alive = target.FindProcess, target.Running
	}
	c.keep = &keeper{emit: c.emit}
	c.endingWait = 5 * time.Second
	SlowStep(o.Log, "ffmpeg-probe", "running ffmpeg to read its version", func() {
		c.ffmpeg, c.ffErr = encode.Find(o.Env.FFmpeg)
	})
	o.Log.SetEmitter(c.emit)
	c.fin = c.newFinisher()
	return c
}

// SetBroadcaster connects the core to the bus server.
func (c *Core) SetBroadcaster(fn func(method string, payload any)) {
	c.emitMu.Lock()
	defer c.emitMu.Unlock()
	c.broadcast = fn
}

// SetShutdown is called by core.shutdown once the session has stopped.
func (c *Core) SetShutdown(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.shutdown = fn
}

func (c *Core) emit(method string, payload any) {
	for _, list := range c.playlists() {
		list.observe(payload)
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return
	}
	c.emitMu.Lock()
	// Log lines stay out of the backlog: a late client reads them from
	// log.tail, and here they would push track events out.
	switch method {
	case proto.EventLevel, proto.EventLog:
	case proto.EventTrackEncoding:
		if ev, ok := payload.(proto.TrackEncodingEvent); ok {
			c.encodingNow(ev.ID, &proto.Event{Method: method, Params: raw})
		}
	default:
		c.recent = append(c.recent, proto.Event{Method: method, Params: raw})
		if len(c.recent) > recentEvents {
			c.recent = c.recent[len(c.recent)-recentEvents:]
		}
		switch ev := payload.(type) {
		case proto.TrackFinishedEvent:
			c.encodingNow(ev.ID, nil)
		case proto.TrackSkippedEvent:
			c.encodingNow(ev.ID, nil)
		}
	}
	b := c.broadcast
	c.emitMu.Unlock()
	if b != nil {
		b(method, json.RawMessage(raw))
	}
}

// encodingNow sets take id's last track.encoding, or forgets it (nil) once
// the take is saved or skipped. emitMu is held.
func (c *Core) encodingNow(id string, ev *proto.Event) {
	i := slices.Index(c.encodeOf, id)
	switch {
	case ev == nil && i >= 0:
		c.encodeOf = slices.Delete(c.encodeOf, i, i+1)
		c.encoding = slices.Delete(c.encoding, i, i+1)
	case ev != nil && i >= 0:
		c.encoding[i] = *ev
	case ev != nil:
		c.encodeOf = append(c.encodeOf, id)
		c.encoding = append(c.encoding, *ev)
	}
}

// Startup logs the resolved target first, so a wrong environment is the
// first line of the log, and repairs what a crashed session left behind.
func (c *Core) Startup() {
	c.log.Infof("target %s", c.env.Target)
	c.log.Infof("config %s", c.store.Path())
	for _, w := range c.store.Warnings() {
		c.log.Infof("config: %s", w)
	}
	if c.ffErr != nil {
		c.log.Errorf("%v", c.ffErr)
	} else {
		c.log.Infof("ffmpeg %s (%s)", c.ffmpeg.Path, c.ffmpeg.Version)
	}
	c.recoverCrash()
	SlowStep(c.log, "temp-sweep", "looking for temporary files an earlier run left in the output folder", func() {
		c.sweepTemp(time.Now())
	})
}

// staleTemp is how long a temp file stays untouched before a new run
// removes it: another computer may record to the same folder.
const staleTemp = 10 * time.Minute

// sweepTemp removes the takes and covers an earlier run left in the temp
// folder when it stopped without cleaning up. A new run holds no take for
// track.keep yet, so none of them can still be saved.
func (c *Core) sweepTemp(now time.Time) {
	dir := filepath.Join(c.store.Values().Path(settings.OutputDir), ".spytify")
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	removed := 0
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !(strings.HasSuffix(name, ".wav") || strings.HasPrefix(name, "cover-")) {
			continue
		}
		info, err := e.Info()
		if err != nil || now.Sub(info.ModTime()) < staleTemp {
			continue
		}
		if os.Remove(filepath.Join(dir, name)) == nil {
			removed++
		}
	}
	if removed > 0 {
		c.log.Infof("removed %d temporary files an earlier run left in %s", removed, dir)
	}
}

// WatchTarget reports the player process appearing and exiting.
func (c *Core) WatchTarget(ctx context.Context) {
	c.recoverAtLaunch()
	t := time.NewTicker(2 * time.Second)
	defer t.Stop()
	for {
		c.pollTarget()
		select {
		case <-ctx.Done():
			return
		case now := <-t.C:
			// The same ticker sees the computer sleep.
			if slept := c.wakes.tick(now); slept > 0 {
				c.log.Infof("the computer woke after about %s asleep", slept.Round(time.Minute))
			}
		}
	}
}

// recoverer is a backend that changes something of the player the system
// remembers, as its output on Windows, and can put it back after a crash.
type recoverer interface{ Recover(target.Target) }

// launchRecoverer is a backend that changes something no process owns, as
// the system's default output on macOS: what a crash left is put back as
// the recorder starts, whether or not the player runs.
type launchRecoverer interface{ RecoverAtLaunch() }

func (c *Core) recoverAtLaunch() {
	r, can := c.backends.(launchRecoverer)
	if !can {
		return
	}
	c.mu.Lock()
	idle := c.sess == nil && !c.starting
	c.mu.Unlock()
	if idle {
		go r.RecoverAtLaunch()
	}
}

func (c *Core) pollTarget() {
	// Once the player's process is known, asking about it alone is enough:
	// listing every process every 2 s forked ps on macOS and read every
	// /proc entry on Linux, player running or not (#835).
	c.mu.Lock()
	pid := c.pid
	c.mu.Unlock()
	if pid != 0 && c.alive != nil && c.alive(c.env.Target, pid) {
		return
	}
	p, ok := c.find(c.env.Target)
	c.mu.Lock()
	changed := ok != c.running || p.PID != c.pid
	c.running, c.pid = ok, p.PID
	idle := c.sess == nil && !c.starting
	c.mu.Unlock()
	if changed {
		// What a crash changed of the player waits until it runs.
		if r, can := c.backends.(recoverer); can && ok && idle {
			go r.Recover(c.env.Target)
		}
		c.emitTarget()
	}
}

// emitTarget says the target's state as it is now.
func (c *Core) emitTarget() {
	c.targetMu.Lock()
	defer c.targetMu.Unlock()
	c.mu.Lock()
	ev := proto.TargetStateEvent{Running: c.running, PID: c.pid, Output: c.output}
	c.mu.Unlock()
	c.emit(proto.EventTargetState, ev)
}

// setOutput keeps the output device the player plays to, nil for none
// known, and says it when it changed. Its name is the user's: it is not
// logged.
func (c *Core) setOutput(o *proto.PlayerOutput) {
	c.mu.Lock()
	same := (o == nil && c.output == nil) || (o != nil && c.output != nil && *o == *c.output)
	c.output = o
	c.mu.Unlock()
	if !same {
		c.emitTarget()
	}
}

// followOutputs keeps the output the session's capture says the player
// plays to until ctx ends, then forgets it.
func (c *Core) followOutputs(ctx context.Context, outputs <-chan capture.Output) {
	defer c.setOutput(nil)
	for {
		select {
		case <-ctx.Done():
			return
		case o := <-outputs:
			if o == (capture.Output{}) {
				c.setOutput(nil)
				continue
			}
			c.setOutput(&proto.PlayerOutput{Name: o.Name, Rate: o.Rate, Default: o.Default, Kind: o.Kind, Bus: o.Bus})
		}
	}
}

// Handle answers one bus action.
func (c *Core) Handle(ctx context.Context, method string, params json.RawMessage) (any, error) {
	decode := func(v any) error {
		if len(params) == 0 || string(params) == "null" {
			return nil
		}
		if err := json.Unmarshal(params, v); err != nil {
			return proto.Errorf(proto.CodeInvalidParams, "invalid params: %v", err)
		}
		return nil
	}
	switch method {
	case proto.MethodCoreInfo:
		return c.Info(), nil
	case proto.MethodSessionStart:
		var p proto.SessionStartParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		opts := SessionOptions{SingleTrack: c.store.Values().Bool(settings.RecorderSingleTrack)}
		if p.SingleTrack != nil {
			opts.SingleTrack = *p.SingleTrack
		}
		id, err := c.StartSession(opts)
		if err != nil {
			return nil, err
		}
		return proto.SessionStartResult{SessionID: id}, nil
	case proto.MethodSessionStop:
		var p proto.SessionStopParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return c.StopSession(p.Now)
	case proto.MethodSessionStatus:
		return c.Status(), nil
	case proto.MethodSettingsGet:
		var p proto.SettingsGetParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		values, unknown := c.store.Get(p.Keys)
		if len(unknown) > 0 {
			return nil, proto.Errorf(proto.CodeInvalidParams, "unknown settings: %v", unknown)
		}
		return proto.SettingsValues{Values: values}, nil
	case proto.MethodSettingsSet:
		var p proto.SettingsSetParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		return c.SetSettings(p.Values)
	case proto.MethodSettingsReset:
		var p proto.SettingsResetParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		changed, err := c.store.Reset(p.Prefix)
		if err != nil {
			return nil, err
		}
		c.applied(changed)
		return proto.Empty{}, nil
	case proto.MethodPlayerControl:
		var p proto.PlayerControlParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := c.Control(p.Cmd); err != nil {
			return nil, err
		}
		return proto.Empty{}, nil
	case proto.MethodPlayerLaunch:
		if _, ok := c.find(c.env.Target); ok {
			return proto.Empty{}, nil
		}
		if err := c.launch(); err != nil {
			return nil, proto.Errorf(proto.CodeTargetNotRunning, "%v", err)
		}
		return proto.Empty{}, nil
	case proto.MethodLogTail:
		var p proto.LogTailParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if p.Lines <= 0 {
			p.Lines = 100
		}
		return proto.LogTailResult{Lines: c.log.Tail(p.Lines)}, nil
	case proto.MethodEventsRecent:
		c.emitMu.Lock()
		defer c.emitMu.Unlock()
		return proto.EventsRecentResult{Events: slices.Concat(c.recent, c.encoding)}, nil
	case proto.MethodTrackKeep:
		var p proto.TrackKeepParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if err := c.Keep(p.ID); err != nil {
			return nil, err
		}
		return proto.Empty{}, nil
	case proto.MethodTrackStopEncode:
		var p proto.TrackStopEncodeParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		if !c.fin.stop(p.ID) {
			return nil, proto.Errorf(proto.CodeNotAvailable, "this take is no longer on its way to its file: it was saved or skipped")
		}
		return proto.Empty{}, nil
	case proto.MethodCoreShutdown:
		var p proto.CoreShutdownParams
		if err := decode(&p); err != nil {
			return nil, err
		}
		go c.Shutdown(p.StopEncodes)
		return proto.Empty{}, nil
	}
	return nil, proto.Errorf(proto.CodeMethodNotFound, "unknown method %q", method)
}

// Info is the core.info result, with the capability probe.
func (c *Core) Info() proto.CoreInfoResult {
	v := c.store.Values()
	t := c.env.Target
	info := proto.CoreInfoResult{
		Version:  proto.Version,
		Protocol: proto.Protocol,
		Platform: runtime.GOOS + "/" + runtime.GOARCH,
		Target:   proto.TargetInfo{Process: joinNames(t.ProcessNames), BundleID: t.BundleID, Launch: t.Launch},
	}
	if runtime.GOOS == "linux" {
		info.Target.MPRIS = joinNames(t.MPRISNames())
	}
	add := func(id proto.CheckID, name string, ok bool, detail string, args ...string) {
		info.Checks = append(info.Checks, proto.Check{ID: id, Name: name, OK: ok, Detail: detail, Args: args})
	}
	add(proto.CheckTarget, "target configured", len(t.ProcessNames) > 0, "SPYTIFY_TARGET_PROCESS="+joinNames(t.ProcessNames), joinNames(t.ProcessNames))
	if p, running := c.find(t); running {
		add(proto.CheckPlayerRunning, "player running", true, fmt.Sprintf("pid %d", p.PID), strconv.Itoa(p.PID))
	} else {
		add(proto.CheckPlayerRunning, "player running", false, "not running")
	}
	if c.ffErr != nil {
		var args []string
		if errors.Is(c.ffErr, encode.ErrBlocked) {
			args = []string{"blocked"}
		}
		add(proto.CheckFFmpeg, "ffmpeg found", false, c.ffErr.Error(), args...)
	} else {
		add(proto.CheckFFmpeg, "ffmpeg found", true, c.ffmpeg.Version)
		if preset, ok := encode.PresetFor(v.String(settings.EncodeFormat)); ok && preset.Encoder != "" && preset.Encoder != "flac" {
			name := "encoder " + preset.Encoder
			var has bool
			var err error
			SlowStep(c.log, "encoders", "running ffmpeg to list its encoders", func() { has, err = c.ffmpeg.HasEncoder(preset.Encoder) })
			if err != nil {
				// Not an encoder the build lacks: ffmpeg did not run (#972).
				why := "not_run"
				if errors.Is(err, encode.ErrBlocked) {
					why = "blocked"
				}
				c.log.Infof("ffmpeg could not run to list its encoders: %v", err)
				add(proto.CheckEncoder, name, false, "ffmpeg could not run: "+err.Error(), preset.Encoder, preset.Format, why)
			} else {
				add(proto.CheckEncoder, name, has, "for encode.format="+preset.Format, preset.Encoder, preset.Format)
			}
		}
	}
	SlowStep(c.log, "backend-probe", "checking what recording needs on this system", func() {
		info.Checks = append(info.Checks, c.backends.Probe(t)...)
	})
	var silent map[string]string
	if f := c.silent.Load(); f != nil {
		silent = *f
	}
	info.Checks = append(info.Checks, playerHeardCheck(silent))
	dir := v.Path(settings.OutputDir)
	var err error
	var facts map[string]string
	SlowStep(c.log, "output-check", "checking that the output folder can be written to", func() {
		err = outputWritable(dir)
		facts = outputFacts(dir, err, v.String(settings.OutputDir) == settings.Defaults().String(settings.OutputDir))
	})
	if err != nil {
		check := proto.Check{ID: proto.CheckOutputWritable, Name: "output folder writable", Detail: err.Error(), Facts: facts}
		if denied(err) {
			check.Args = []string{"denied"}
		}
		info.Checks = append(info.Checks, check)
		c.log.Infof("output folder not writable: %v (%s)", err, formatFacts(facts))
	} else {
		info.Checks = append(info.Checks, proto.Check{ID: proto.CheckOutputWritable, Name: "output folder writable", OK: true, Detail: dir, Facts: facts})
	}
	if c.crashed != "" {
		info.Warnings = append(info.Warnings, c.crashed)
	}
	info.Warnings = append(info.Warnings, "turn crossfade and gapless playback off in the player")
	if v.Bool(settings.PlayerMuteOutput) && runtime.GOOS == "windows" {
		info.Warnings = append(info.Warnings, "player.mute_output is not applied on Windows in the alpha")
	}
	return info
}

func joinNames(names []string) string {
	out := ""
	for i, n := range names {
		if i > 0 {
			out += ","
		}
		out += n
	}
	return out
}

// denied says whether the system refused a write, access denied, on any
// OS: the window words it per OS (on Windows, ransomware protection
// refuses writes to the folders it holds from programs it does not allow).
func denied(err error) bool { return errors.Is(err, fs.ErrPermission) }

func outputWritable(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".spytify-probe-*")
	if err != nil {
		return err
	}
	f.Close()
	os.Remove(f.Name())
	return nil
}

// SetSettings validates, persists and broadcasts a settings change.
func (c *Core) SetSettings(values map[string]any) (proto.SettingsSetResult, error) {
	applied, rejected, changed, err := c.store.Set(values)
	if err != nil {
		return proto.SettingsSetResult{}, err
	}
	c.applied(changed)
	if applied == nil {
		applied = []string{}
	}
	return proto.SettingsSetResult{Applied: applied, Rejected: rejected}, nil
}

func (c *Core) applied(changed map[string]any) {
	if len(changed) == 0 {
		return
	}
	c.emit(proto.EventSettingsChanged, proto.SettingsValues{Values: changed})
}

// StartSession starts recording. It fails when a session runs or is
// starting, ffmpeg is missing, or the player cannot be found or launched.
// Opening the player takes a second or more: a start that came meanwhile,
// as from Record clicked twice, would have run a second session on the
// same tracks and files (#969, #970). The last session says idle before it
// has closed its capture and given its place up: a start then, as from
// Record clicked once the window says idle, waits for it.
func (c *Core) StartSession(opts SessionOptions) (string, error) {
	c.mu.Lock()
	if s, done := c.sess, c.done; s != nil && s.ended.Load() {
		c.mu.Unlock()
		t := time.NewTimer(c.endingWait)
		select {
		case <-done:
		case <-t.C:
		}
		t.Stop()
		c.mu.Lock()
	}
	switch {
	case c.sess != nil:
		c.mu.Unlock()
		return "", proto.Errorf(proto.CodeSessionActive, "a session is already running")
	case c.starting:
		c.mu.Unlock()
		return "", proto.Errorf(proto.CodeSessionActive, "a session is already starting")
	}
	c.starting = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.starting = false
		c.mu.Unlock()
	}()
	if c.ffErr != nil {
		return "", proto.Errorf(proto.CodeFFmpegMissing, "%v", c.ffErr)
	}
	if err := outputWritable(c.store.Values().Path(settings.OutputDir)); err != nil {
		return "", proto.Errorf(proto.CodeOutputDir, "the output folder cannot be written to: %v", err)
	}
	if err := c.ensureTarget(); err != nil {
		return "", err
	}
	capt, np, err := c.backends.New(c.env.Target)
	if err != nil {
		return "", proto.Errorf(proto.CodeUnsupported, "%v", err)
	}
	// Raised before the watch begins, so the first volume it reports is
	// the session's own, not the one just replaced.
	restore := c.pinVolume(np)
	ctx, cancel := context.WithCancel(context.Background())
	events, err := np.Watch(ctx, c.env.Target)
	if err != nil {
		cancel()
		capt.Close()
		restore()
		return "", proto.Errorf(proto.CodeTargetNotRunning, "player interface: %v", err)
	}
	if _, err := capt.Open(ctx, c.env.Target); err != nil {
		cancel()
		capt.Close()
		restore()
		return "", proto.Errorf(proto.CodeTargetNotRunning, "capture: %v", err)
	}
	// The window shows the output the player plays to while the session
	// records: the capture, which runs then, says it.
	followed := make(chan struct{})
	if o, ok := capt.(capture.Outputter); ok {
		go func() {
			defer close(followed)
			c.followOutputs(ctx, o.Outputs())
		}()
	} else {
		close(followed)
	}

	started := time.Now()
	id := started.Format("20060102-150405")
	// The playlist follows the session's tracks, and the ones track.keep
	// saves after it, until the next session. output.playlist and
	// output.dir are read as it writes, so a change mid-session counts.
	list := newPlaylist(func() string {
		return c.store.Values().Path(settings.OutputDir)
	}, started, func() bool {
		return c.store.Values().Bool(settings.OutputPlaylist)
	}, c.log)
	list.names, list.session = &c.names, id
	c.follow(list)
	c.playlist.Store(list)
	fin := c.fin
	tally := fin.begin()
	s := newSession(id, sessionDeps{
		values:       c.store.Values,
		emit:         c.emit,
		log:          c.log,
		fin:          fin,
		control:      np.Control,
		mute:         adMuter(np),
		watchSilence: true,
		silence: func(facts map[string]string) {
			if facts == nil {
				c.silent.Store(nil)
				return
			}
			c.silent.Store(&facts)
		},
		sinceWake:     func() (time.Duration, bool) { return c.wakes.since(time.Now()) },
		playlist:      list.name,
		list:          list,
		health:        captureHealth(capt),
		defaultPlayer: c.env.Target.IsDefault(),
	}, opts)
	if c.store.Values().Bool(settings.PlayerMuteOutput) && runtime.GOOS == "windows" {
		c.log.Infof("player.mute_output is not applied on Windows in the alpha; the player stays audible")
	}

	done := make(chan struct{})
	c.mu.Lock()
	c.sess, c.np, c.done = s, np, done
	if d := c.store.Values().Duration(settings.RecorderSessionTimer); d > 0 {
		c.timer = time.AfterFunc(d, func() {
			c.log.Infof("session timer of %s reached", d)
			s.Stop(false)
		})
	}
	c.mu.Unlock()

	c.log.Infof("session %s started", id)
	go func() {
		// Aside: a desktop slow to answer must not hold up the recording.
		letSleep := make(chan func(), 1)
		go func() { letSleep <- c.stayAwake() }()
		s.Run(ctx, capt.Frames(), events)
		cancel()
		<-followed
		capt.Close()
		restore()
		c.mu.Lock()
		if c.timer != nil {
			c.timer.Stop()
			c.timer = nil
		}
		c.sess, c.np = nil, nil
		c.mu.Unlock()
		// Its takes still on their way to their files go on: the session
		// is counted once they are saved.
		fin.then(func() {
			cnt := tally.get()
			c.log.Infof("session %s ended: %d recorded, %d skipped", id, cnt.Recorded, cnt.Skipped)
			// Its takes saved after it are in its playlist once it is counted.
			c.unfollow(list)
			// Not before: a computer idle for hours may sleep at once.
			select {
			case release := <-letSleep:
				release()
			default:
				// The system has not answered yet: it must not hold up
				// the takes after these, nor a shutdown. Let go once it
				// answers.
				go func() { (<-letSleep)() }()
			}
		})
		close(done)
	}()
	return id, nil
}

// stayAwake keeps the computer awake for a session, until the returned
// function is called, unless recorder.keep_awake is off as it starts. A
// session records without it all the same.
func (c *Core) stayAwake() func() {
	if c.keepAwake == nil || !c.store.Values().Bool(settings.RecorderKeepAwake) {
		return func() {}
	}
	release, err := c.keepAwake()
	if err != nil {
		c.log.Infof("the computer may go to sleep during the session: %v", err)
		return func() {}
	}
	return release
}

// follow has list follow the core's events until as many unfollow.
func (c *Core) follow(list *playlist) {
	c.savingMu.Lock()
	defer c.savingMu.Unlock()
	if c.saving == nil {
		c.saving = map[*playlist]int{}
	}
	c.saving[list]++
}

// unfollow undoes a follow: with none left, the playlist is written as it
// stands.
func (c *Core) unfollow(list *playlist) {
	c.savingMu.Lock()
	c.saving[list]--
	done := c.saving[list] <= 0
	if done {
		delete(c.saving, list)
	}
	c.savingMu.Unlock()
	if done {
		list.flush()
	}
}

// playlists are the ones that follow the core's events: the last
// session's, and the earlier ones whose takes are still being saved. Each
// takes in only its own session's tracks.
func (c *Core) playlists() []*playlist {
	last := c.playlist.Load()
	c.savingMu.Lock()
	defer c.savingMu.Unlock()
	out := make([]*playlist, 0, len(c.saving)+1)
	if last != nil {
		out = append(out, last)
	}
	for l := range c.saving {
		if l != last {
			out = append(out, l)
		}
	}
	return out
}

// StopSession stops the running session.
func (c *Core) StopSession(now bool) (proto.SessionStopResult, error) {
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s == nil {
		return proto.SessionStopResult{}, proto.Errorf(proto.CodeNoSession, "no session is running")
	}
	s.Stop(now)
	st := s.Status()
	return proto.SessionStopResult{Recorded: st.Counters.Recorded, Skipped: st.Counters.Skipped, Stopping: !now}, nil
}

// newFinisher makes the core's finisher, which moves the file counter on,
// holds takes cut short for track.keep, and stops the recording when the
// counter is full or the output folder lost.
func (c *Core) newFinisher() *finisher {
	fin := newFinisher(c.store.Values, c.ffmpeg, c.emit, c.log)
	fin.keep = c.keep
	fin.advance = func(next int64) {
		if _, err := c.SetSettings(map[string]any{settings.OutputCounterNext.String(): next}); err != nil {
			c.log.Errorf("the counter could not move on to %d: %v", next, err)
		}
	}
	// Not on the finisher's goroutine: stopping waits for the session.
	stop := func() { go func() { _, _ = c.StopSession(true) }() }
	fin.full, fin.lost = stop, stop
	return fin
}

// Keep saves the held take after all, as "<title> (partial)", or as
// "<title> (low quality)" when that is why it was skipped: the last one
// cut short, stopped, moved along its track bar or recorded in low
// quality, until the next track is saved. id names it; empty takes the one
// there is.
func (c *Core) Keep(id string) error {
	if c.ffErr != nil {
		return proto.Errorf(proto.CodeFFmpegMissing, "%v", c.ffErr)
	}
	j, ok := c.keep.claim(id)
	if !ok {
		return proto.Errorf(proto.CodeNotAvailable, "this take can no longer be saved: only the last one cut short or in low quality can, until the next track is saved")
	}
	suffix := " (partial)"
	if j.rejected == proto.SkipLowQuality {
		suffix = " (low quality)"
	}
	j.keep, j.partial, j.rejected = true, true, ""
	j.suffix = suffix
	// Counted in the running session, or the last one, as it is saved now,
	// and in its own session's playlist, which follows it until it is.
	j.tally = nil
	if list := j.list; list != nil {
		c.follow(list)
		c.fin.enqueue(j)
		c.fin.then(func() { c.unfollow(list) })
		return nil
	}
	c.fin.enqueue(j)
	return nil
}

// Wait blocks until the running session (if any) has ended, and the takes
// on their way to their files are saved or skipped.
func (c *Core) Wait() {
	c.mu.Lock()
	done := c.done
	c.mu.Unlock()
	if done != nil {
		<-done
	}
	c.fin.wait()
}

// Status is the session.status result.
func (c *Core) Status() proto.SessionStatusResult {
	c.mu.Lock()
	s := c.sess
	c.mu.Unlock()
	if s == nil {
		return proto.SessionStatusResult{State: proto.StateIdle}
	}
	return s.Status()
}

// Control sends a transport command to the player, or sets its own volume
// to 100% for full_volume.
func (c *Core) Control(cmd proto.PlayerCmd) error {
	switch cmd {
	case proto.CmdPlay, proto.CmdPause, proto.CmdNext, proto.CmdPrevious, proto.CmdRestart, proto.CmdFullVolume:
	default:
		return proto.Errorf(proto.CodeInvalidParams, "cmd must be play, pause, next, previous, restart or full_volume")
	}
	c.mu.Lock()
	np := c.np
	c.mu.Unlock()
	if np == nil {
		_, fresh, err := c.backends.New(c.env.Target)
		if err != nil {
			return proto.Errorf(proto.CodeUnsupported, "%v", err)
		}
		np = fresh
	}
	send := np.Control
	if cmd == proto.CmdFullVolume {
		send = func(proto.PlayerCmd) error { return np.SetVolume(1) }
	}
	if err := send(cmd); err != nil {
		if errors.Is(err, meta.ErrUnsupported) {
			return proto.Errorf(proto.CodeUnsupported, "the player does not accept %q", cmd)
		}
		if errors.Is(err, meta.ErrNoMediaSession) || errors.Is(err, meta.ErrNoAppID) {
			perr := proto.Errorf(proto.CodeNoMediaSession, "%v", err)
			switch {
			case errors.Is(err, meta.ErrNoAppID):
				perr.Data = proto.NoAppID
			case c.env.Target.IsDefault():
				perr.Data = proto.DefaultPlayer
			}
			return perr
		}
		return err
	}
	if cmd == proto.CmdRestart {
		c.mu.Lock()
		s := c.sess
		c.mu.Unlock()
		if s != nil {
			s.RestartAsked()
		}
	}
	return nil
}

// Shutdown stops the session, then calls the shutdown hook once the takes
// on their way to their files are saved; stopEncodes stops them instead,
// and they are not saved.
func (c *Core) Shutdown(stopEncodes bool) {
	_, _ = c.StopSession(true)
	c.mu.Lock()
	done := c.done
	c.mu.Unlock()
	if done != nil {
		<-done
	}
	if stopEncodes {
		c.fin.stopAll()
	}
	c.fin.wait()
	c.keep.drop()
	if list := c.playlist.Load(); list != nil {
		list.flush()
	}
	c.mu.Lock()
	fn := c.shutdown
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// ensureTarget launches the player with SPYTIFY_TARGET_LAUNCH when it is
// not running, retrying 5 times 3 seconds apart as v1 did.
// launch starts the player: SPYTIFY_TARGET_LAUNCH when it is set (a shell
// command, so cmd /C on Windows), else the OS's own way to open an app by
// its bundle id or name, which on Windows is the shell with no cmd.exe.
func (c *Core) launch() error {
	t := c.env.Target
	var cmd *exec.Cmd
	switch {
	case t.Launch != "" && runtime.GOOS == "windows":
		cmd = proc.Command("cmd", "/C", t.Launch)
	case t.Launch != "":
		cmd = proc.Command("/bin/sh", "-c", t.Launch)
	case len(t.ProcessNames) == 0:
		return errors.New("no player chosen")
	case runtime.GOOS == "darwin" && t.BundleID != "":
		cmd = proc.Command("/usr/bin/open", "-b", t.BundleID)
	case runtime.GOOS == "darwin":
		cmd = proc.Command("/usr/bin/open", "-a", t.ProcessNames[0])
	case runtime.GOOS == "windows":
		c.log.Infof("starting the player: ShellExecuteEx open %s", t.ProcessNames[0])
		if err := openApp(t.ProcessNames[0]); err != nil {
			return fmt.Errorf("start the player: %w", err)
		}
		return nil
	default:
		cmd = proc.Command(t.ProcessNames[0])
	}
	c.log.Infof("starting the player: %s", strings.Join(cmd.Args, " "))
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start the player: %w", err)
	}
	go cmd.Wait()
	return nil
}

func (c *Core) ensureTarget() error {
	if _, ok := c.find(c.env.Target); ok {
		return nil
	}
	if c.env.Target.Launch == "" {
		return proto.Errorf(proto.CodeTargetNotRunning, "%s is not running", joinNames(c.env.Target.ProcessNames))
	}
	if err := c.launch(); err != nil {
		return proto.Errorf(proto.CodeTargetNotRunning, "%v", err)
	}
	for i := 0; i < 5; i++ {
		time.Sleep(3 * time.Second)
		if _, ok := c.find(c.env.Target); ok {
			return nil
		}
	}
	return proto.Errorf(proto.CodeTargetNotRunning, "%s did not start", joinNames(c.env.Target.ProcessNames))
}

type crashMarker struct {
	Volume float64 `json:"volume"`
}

func (c *Core) markerPath() string { return filepath.Join(c.env.StateDir, "session.json") }

// adMuter sets the player's volume to 0 and back, for recorder.mute_ads.
func adMuter(np meta.NowPlaying) func(on bool) error {
	saved := 1.0
	return func(on bool) error {
		if !on {
			return np.SetVolume(saved)
		}
		v, err := np.Volume()
		if err != nil {
			return err
		}
		saved = v
		return np.SetVolume(0)
	}
}

// pinVolume sets the player to 100% for the session and returns the undo.
// A marker file lets the next start undo it after a crash.
func (c *Core) pinVolume(np meta.NowPlaying) func() {
	vol, err := np.Volume()
	if err != nil || vol >= 0.999 {
		return func() {}
	}
	if err := np.SetVolume(1); err != nil {
		c.log.Infof("player volume is %.0f%% and cannot be raised: %v", vol*100, err)
		return func() {}
	}
	c.log.Infof("player volume raised from %.0f%% to 100%% for the session", vol*100)
	if b, err := json.Marshal(crashMarker{Volume: vol}); err == nil {
		_ = os.MkdirAll(c.env.StateDir, 0o700)
		_ = os.WriteFile(c.markerPath(), b, 0o600)
	}
	return func() {
		if err := np.SetVolume(vol); err != nil {
			c.log.Infof("could not restore the player volume: %v", err)
		}
		_ = os.Remove(c.markerPath())
	}
}

func (c *Core) recoverCrash() {
	b, err := os.ReadFile(c.markerPath())
	if err != nil {
		return
	}
	var m crashMarker
	if json.Unmarshal(b, &m) != nil {
		os.Remove(c.markerPath())
		return
	}
	if _, ok := c.find(c.env.Target); !ok {
		return
	}
	SlowStep(c.log, "crash-recovery", "restoring the player volume an unclean stop left raised", func() {
		_, np, err := c.backends.New(c.env.Target)
		if err == nil {
			err = np.SetVolume(m.Volume)
		}
		if err != nil {
			// The marker stays for the next start, which tries again.
			c.log.Infof("could not restore the player volume to %.0f%% after an unclean stop: %v", m.Volume*100, err)
			return
		}
		c.log.Infof("restored the player volume to %.0f%% after an unclean stop", m.Volume*100)
		os.Remove(c.markerPath())
	})
}
