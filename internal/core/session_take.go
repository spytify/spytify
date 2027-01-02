package core

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"time"

	"github.com/spytify/spytify/internal/capture"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/place"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/pkg/proto"
)

func (s *Session) onChunk(ch capture.Chunk) {
	if len(ch.Data) == 0 || !ch.Format.Valid() {
		return
	}
	s.lastChunk = time.Now()
	if s.stalled {
		s.stalled = false
		s.deps.log.Infof("audio from the capture again")
	}
	if s.ring == nil || ch.Format != s.ring.Format() {
		s.checkQuality(ch.Format)
	}
	switch {
	case s.ring == nil:
		s.formatChange(ch.Format)
	case ch.Format != s.ring.Format() && s.ring.End() == 0:
		// Metadata arrived before any audio and the ring guessed the
		// format; no frame has been captured, so nothing changes format.
		s.reformat(ch.Format)
	case ch.Format != s.ring.Format():
		s.formatChange(ch.Format)
	}
	peaks, rms := ch.Format.ChannelLevels(ch.Data)
	if slices.Max(peaks) > s.silenceDB {
		s.lastSound = time.Now()
		s.trackHeard = true
		s.hear()
	}
	data := ch.Data
	if s.pausing {
		if data = s.excise(ch.Format, data, s.ring, s.pauseFloor, s.silenceDB); len(data) == 0 {
			s.progress()
			return
		}
	}
	s.makeRoom(int64(len(data) / ch.Format.FrameBytes()))
	if slices.Max(peaks) <= pcm.Silence {
		s.zeroRun += int64(len(data) / ch.Format.FrameBytes())
	} else {
		s.zeroRun = 0
	}
	if lost := s.ring.Append(data); lost > 0 {
		s.deps.fin.addOverruns(lost)
		s.deps.emit(proto.EventError, proto.ErrorEvent{Code: proto.ErrorRingOverflow, Msg: fmt.Sprintf("%d frames lost", lost)})
		if s.cur != nil && !s.cur.ghost {
			s.cur.partial = true
		}
	}
	s.checkSeam()
	s.meter(peaks, rms, len(ch.Data)/ch.Format.FrameBytes())
	s.progress()
}

// makeRoom keeps the ring from overflowing when no notification comes: the
// pending change is resolved with what is there, and a track that outlives
// its declared length loses that length.
func (s *Session) makeRoom(n int64) {
	if s.ring.Free() >= n {
		return
	}
	need := s.ring.Start() + n - s.ring.Free()
	if s.pend != nil && s.pend.earliest() < need {
		s.tryResolve(true)
	}
	if c := s.cur; c != nil && c.drained < need {
		if c.provisional {
			s.expireProvisional(c)
		}
		if c.awaitStart {
			c.awaitStart = false
			s.announce(c)
		}
		if c.length > 0 && need > c.start+c.length-s.window {
			if !s.warnedLen {
				s.deps.log.Infof("no track change by the declared end of %q; recording on until the next one", c.info.Title)
				s.warnedLen = true
			}
			c.length, c.outlived = 0, true
		}
		s.write(c, c.drained, need)
	}
	s.ring.Discard(need)
}

func (s *Session) progress() {
	if s.pend != nil {
		s.tryResolve(false)
	}
	if c := s.cur; c != nil {
		if c.provisional && s.ring.End()-c.start > s.ms(provisionalMs) {
			s.expireProvisional(c)
		}
		if c.awaitStart {
			s.tryStart(c, false)
		}
	}
	s.drain()
}

func (s *Session) drain() {
	r := s.ring
	c := s.cur
	if c == nil {
		r.Discard(r.End() - s.holdback)
		return
	}
	limit := r.End() - s.holdback
	if c.awaitStart || c.provisional {
		limit = c.start
	}
	if c.length > 0 {
		if e := c.origin + c.length - s.window; limit > e {
			limit = e
		}
	}
	if s.pend != nil && limit > s.pend.earliest() {
		limit = s.pend.earliest()
	}
	if limit > c.drained {
		s.write(c, c.drained, limit)
	}
	keep := c.drained
	if c.awaitStart || c.provisional {
		keep = c.start
	}
	r.Discard(keep)
}

func (s *Session) write(c *segment, from, to int64) {
	if from < c.start {
		from = c.start
	}
	if to <= from {
		if to > c.drained {
			c.drained = to
		}
		return
	}
	s.written = s.ring.AppendBytes(s.written[:0], from, to)
	data := s.written
	if c.soundAt < 0 {
		if at, ok := firstAbove(s.ring.Format(), data, s.silenceDB, s.block); ok {
			c.soundAt = from + at
		}
	}
	if c.w != nil {
		if _, err := c.w.Write(data); err != nil && !s.reopen(c, err) {
			s.dropWriter(c)
			c.reason = proto.SkipIncomplete
			if !s.outOfRoom(err) {
				s.writeFailed(c, proto.ErrorWrite, err)
			}
		}
	}
	c.drained = to
}

func (s *Session) dropWriter(c *segment) {
	if c.w != nil {
		path := c.w.Path()
		_ = c.w.Close()
		_ = os.Remove(path)
		c.w = nil
	}
}

// tryResolve cuts at the pending change once the audio it needs is in the
// ring, or right away when force is set.
func (s *Session) tryResolve(force bool) bool {
	p := s.pend
	r := s.ring
	if p == nil {
		return false
	}
	cut, by, ok := s.resolve(r, p, s.cur, force)
	if !ok {
		return false
	}
	f := r.Format()
	s.deps.log.Debugf("cut for %q at %d ms (kind %d, noticed at %d ms, window %d..%d ms)",
		p.info.Title, f.MsFromFrames(cut), p.kind, f.MsFromFrames(p.at), f.MsFromFrames(p.lo), f.MsFromFrames(p.hi))
	s.pend = nil
	how := &proto.TrackCut{Kind: p.kind.String(), By: by, OffsetMs: f.MsFromFrames(cut) - f.MsFromFrames(p.at)}
	s.resolving = p
	s.cutAt(cut, p.info, p.kind == changeFirst, p.restart, how)
	s.resolving = nil
	return true
}

// cutAt ends the current segment at cut and starts the next one there.
func (s *Session) cutAt(cut int64, info meta.TrackInfo, first, restart bool, how *proto.TrackCut) {
	prev := s.cur
	afterAd := false
	if prev != nil && restart {
		prev.partial = true
	}
	if prev != nil {
		s.write(prev, prev.drained, cut)
		s.closeSegment(prev, cut)
		afterAd = prev.reason == proto.SkipAd
	}
	s.cur = nil
	if s.stop == stopGraceful || s.done {
		s.finish()
		return
	}
	seg := s.newSegment(info, cut)
	seg.cut = how
	if afterAd && !first {
		// The next track starts at its first sound, which keeps an
		// advert's tail out of it.
		seg.awaitStart = true
		seg.startDeadline = cut + s.ms(startTimeoutMs)
	}
	s.cur = seg
	s.announce(seg)
	s.refreshState()
	s.stopIfDiskFull()
}

func (s *Session) tryStart(c *segment, force bool) {
	at, ok := s.firstSound(s.ring, c.start)
	if !ok {
		if !force && s.ring.End() < c.startDeadline {
			return
		}
		at = c.start
	}
	s.deps.log.Debugf("%q starts at its first sound, %d ms", c.info.Title, s.ring.Format().MsFromFrames(at))
	c.start, c.drained, c.awaitStart, c.soundAt = at, at, false, -1
	s.announce(c)
}

// unheard says whether take c has played no sound from its start up to the
// ring's end: none written, and none still to be. A ghost, a provisional
// take, and one not announced or still waiting for its first sound, have
// their own ways.
func (s *Session) unheard(c *segment, at int64) bool {
	if c.ghost || c.provisional || c.awaitStart || !c.announced || c.soundAt >= 0 || at < c.start {
		return false
	}
	_, heard := s.ring.FirstAbove(max(c.start, c.drained), s.silenceDB, s.block)
	return !heard
}

// takeAgain starts take c again at at, its item started over before any of
// it was heard: it stays one take, whose start, and the end its length
// gives, move there. What it wrote, silence alone, goes.
func (s *Session) takeAgain(c *segment, info meta.TrackInfo, at int64) {
	s.deps.log.Debugf("%q: none of it was heard, its take starts again at %d ms", info.Title, s.ring.Format().MsFromFrames(at))
	if c.w != nil {
		s.dropWriter(c)
		w, err := s.tempWAV(c.id, c.format)
		if err != nil {
			c.reason = proto.SkipIncomplete
			s.writeFailed(c, proto.ErrorTempFile, err)
		} else {
			c.w, c.opened = w, time.Now()
		}
	}
	c.info, c.start, c.origin, c.drained, c.soundAt = info, at, at, at, -1
	if info.LengthMs > 0 {
		c.length, c.outlived = c.format.FramesFromMs(info.LengthMs), false
	}
	// Its silence is watched from here, as a track's from its start.
	s.trackStarted, s.trackHeard = time.Now(), false
	s.refreshState()
}

func (s *Session) newSegment(info meta.TrackInfo, start int64) *segment {
	s.n++
	f := s.ring.Format()
	seg := &segment{
		id:      fmt.Sprintf("%s-%03d", s.id, s.n),
		info:    info,
		format:  f,
		start:   start,
		origin:  start,
		drained: start,
		length:  f.FramesFromMs(info.LengthMs),
		soundAt: -1,
		// Started while the volume is still under 100%, the take is
		// quieter, unless the volume is back before its first sound.
		lowVolume: s.volumeLow,
	}
	s.classify(seg)
	return seg
}

// isAd tells whether item info is an ad: the player says so, or it is
// short and has no album (recorder.skip_short_untitled).
func isAd(info meta.TrackInfo, v settings.Values) bool {
	short := v.Int(settings.RecorderSkipShortUntitled)
	return info.IsAdvert() || (short > 0 && info.LengthMs > 0 && info.LengthMs < short*1000 && info.Album == "")
}

// classify decides whether a segment is recorded, and opens its temp file.
func (s *Session) classify(seg *segment) {
	v := s.deps.values()
	seg.reason, seg.recorded = "", recordedFile{}
	if isAd(seg.info, v) {
		seg.reason = proto.SkipAd
	}
	if seg.reason == "" && v.Duplicates() == settings.DuplicatesSkip {
		if f, ok := s.deps.fin.find(seg.info, v); ok {
			seg.reason, seg.recorded = proto.SkipDuplicate, f
		}
	}
	if seg.reason == "" && !seg.ghost && !seg.provisional {
		// The takes held for Keep anyway give the recording its room
		// back first: the disk is full only once none is left.
		s.deps.fin.keep.fit()
		if free, ok := diskFree(v.Path(settings.OutputDir)); ok && free < place.MinFreeBytes {
			s.reportDiskFull(free)
			seg.reason = proto.SkipIncomplete
			return
		}
		w, err := s.tempWAV(seg.id, seg.format)
		if err != nil {
			seg.reason = proto.SkipIncomplete
			s.writeFailed(seg, proto.ErrorTempFile, err)
			return
		}
		seg.w, seg.opened = w, time.Now()
	}
}

// tempWAV creates a track's temp file. A temp folder deleted while the
// session runs, by hand with the files around it, is made again.
func (s *Session) tempWAV(id string, f pcm.Format) (*pcm.WAVWriter, error) {
	path := filepath.Join(s.tmpDir, id+".wav")
	w, err := createTake(path, f)
	if errors.Is(err, fs.ErrNotExist) && os.MkdirAll(s.tmpDir, 0o755) == nil {
		return createTake(path, f)
	}
	return w, err
}

// openTake opens a take's temp file; tests replace it with one whose
// writes fail as they do on a full disk or a share that dropped.
var openTake = func(path string) (pcm.File, error) {
	return os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
}

func createTake(path string, f pcm.Format) (*pcm.WAVWriter, error) {
	file, err := openTake(path)
	if err != nil {
		return nil, err
	}
	return pcm.NewWAV(file, f)
}

// reopenTake opens a take's temp file again, as it is, to go on writing
// to it; tests replace it with one that fails.
var reopenTake = func(path string) (pcm.File, error) {
	return os.OpenFile(path, os.O_WRONLY, 0)
}

// reopen opens a take's temp file again once a write to it failed, and
// goes on with it. A share that dropped, or a drive that slept or was
// dismounted, during a long pause breaks the file held open over it, while
// the folder is back once the computer wakes and the file holds what was
// written before the pause (#1010). A full disk is not tried again, nor a
// file that lost part of what it took. It tells whether the take goes on.
func (s *Session) reopen(c *segment, err error) bool {
	if noRoom(err) {
		return false
	}
	f, rerr := reopenTake(c.w.Path())
	if rerr == nil {
		if rerr = c.w.Reopen(f); rerr == nil {
			s.deps.log.Infof("%q: its temp file stopped taking writes (%v); it was opened again and the take goes on", c.info.Title, err)
			return true
		}
	}
	s.deps.log.Infof("%q: its temp file stopped taking writes and cannot be opened again: %v", c.info.Title, rerr)
	return false
}

// reportDiskFull says the output disk has free bytes left, too few for a
// track, and pauses the player when recorder.pause_on_disk_full asks for
// it; the session then ends (stopIfDiskFull). It is said once.
func (s *Session) reportDiskFull(free int64) {
	if s.diskFull {
		return
	}
	s.diskFull = true
	mb := free / 1e6
	s.deps.emit(proto.EventError, proto.ErrorEvent{Code: proto.ErrorDiskFull, Msg: fmt.Sprintf("only %d MB free in the output folder", mb), FreeMB: &mb})
	if s.deps.values().Bool(settings.RecorderPauseOnDiskFull) {
		go func() { _ = s.deps.control(proto.CmdPause) }()
	}
}

// outOfRoom tells, once a temp file could not be written to, whether the
// disk refused it for want of space: the recording then stops at once, as
// when the space left is found too small before a track (#971). The space
// said is what the disk has left; a disk with more, as one whose quota is
// spent, has none left for the recording.
func (s *Session) outOfRoom(err error) bool {
	if !noRoom(err) {
		return false
	}
	var free int64
	if left, ok := diskFree(s.deps.values().Path(settings.OutputDir)); ok && left < place.MinFreeBytes {
		free = left
	}
	s.reportDiskFull(free)
	s.Stop(true)
	return true
}

// writeFailed reports a temp file that could not be created or written
// to, with what may have broken it: code, or output_dir when the output
// folder went with it.
func (s *Session) writeFailed(c *segment, code proto.ErrorCode, err error) {
	facts := s.writeFacts(c, err)
	if !s.outputLost(err, facts) {
		s.deps.emit(proto.EventError, proto.ErrorEvent{Code: code, Msg: err.Error(), Denied: denied(err), Facts: facts})
	}
}

// writeFacts say what may have broken a temp file, for the bug tracker:
// the error number and where the output folder is, never its path; how
// long the player's last pause lasted, and how long ago it ended; how long
// the take's file had been open; and how long ago the computer woke from
// sleep. A share that dropped, or a drive that went to sleep, during a
// long pause breaks the file held open over it, even with the folder back
// (#971).
func (s *Session) writeFacts(c *segment, err error) map[string]string {
	v := s.deps.values()
	facts := outputFacts(v.Path(settings.OutputDir), err, v.String(settings.OutputDir) == settings.Defaults().String(settings.OutputDir))
	now := time.Now()
	facts["write.pause_s"], facts["write.since_pause_s"] = "none", "none"
	switch {
	case !s.pausedAt.IsZero():
		facts["write.pause_s"], facts["write.since_pause_s"] = wholeSeconds(now.Sub(s.pausedAt)), "paused"
	case !s.resumedAt.IsZero():
		facts["write.pause_s"], facts["write.since_pause_s"] = wholeSeconds(s.pause), wholeSeconds(now.Sub(s.resumedAt))
	}
	facts["write.file_age_s"] = "none"
	if !c.opened.IsZero() {
		facts["write.file_age_s"] = wholeSeconds(now.Sub(c.opened))
	}
	facts["write.since_wake_s"] = "none"
	if s.deps.sinceWake != nil {
		if d, ok := s.deps.sinceWake(); ok {
			facts["write.since_wake_s"] = wholeSeconds(d)
		}
	}
	return facts
}

func wholeSeconds(d time.Duration) string { return strconv.FormatInt(int64(d.Seconds()), 10) }

// outputLost tells, once a temp file could not be created or written to,
// whether the output folder went with it: its drive unplugged or its share
// gone. Nothing more can be recorded then, this track included, and the
// recording stops at once. The folder is only looked at after such an
// error.
func (s *Session) outputLost(err error, facts map[string]string) bool {
	if _, gone := os.Stat(s.tmpDir); gone == nil {
		return false
	}
	s.deps.emit(proto.EventError, proto.ErrorEvent{Code: proto.ErrorOutputDir, Msg: "the output folder cannot be reached, so the recording stopped: " + err.Error(), Facts: facts})
	s.Stop(true)
	return true
}

func (s *Session) announce(seg *segment) {
	if seg.ghost || seg.provisional || seg.announced {
		return
	}
	seg.announced = true
	ev := proto.TrackStartedEvent{Track: trackOf(seg), Cut: seg.cut}
	if seg.format.Valid() {
		ev.Source = new(audioSource(seg.format))
	}
	s.deps.emit(proto.EventTrackStarted, ev)
	switch seg.reason {
	case proto.SkipAd, proto.SkipSeeked, proto.SkipLatePause:
		s.deps.fin.skip(seg.id, seg.reason)
	case proto.SkipDuplicate:
		s.deps.fin.skipped(proto.TrackSkippedEvent{ID: seg.id, Reason: seg.reason, Path: seg.recorded.path, Of: seg.recorded.of})
	}
	if seg.reason != proto.SkipDuplicate {
		return
	}
	switch v := s.deps.values(); {
	case v.Bool(settings.RecorderStopAtRecorded):
		// The playlist's tracks after it are recorded too: the session ends
		// as Stop ends it on a skipped track, at once, and the player waits.
		s.deps.log.Infof("%q is already recorded: the session stops there", seg.info.Title)
		s.atRecorded = true
		go func() {
			if err := s.deps.control(proto.CmdPause); err != nil {
				s.deps.log.Infof("pause at a track already recorded: %v", err)
			}
		}()
		s.Stop(false)
	case v.Bool(settings.RecorderSkipDuplicatesForward):
		// A duplicate is skipped once announced: one paused at its start
		// waits for Play, as next would make a paused player play the next
		// track.
		go func() {
			if err := s.deps.control(proto.CmdNext); err != nil {
				s.deps.log.Infof("skip to next: %v", err)
			}
		}()
	}
}

func (s *Session) closeSegment(c *segment, end int64) {
	if c.ghost || c.provisional {
		return
	}
	// The window was never told of the take: it never played.
	if !c.announced {
		s.dropWriter(c)
		return
	}
	played := end - c.start
	if c.awaitStart || played < 0 {
		played = 0
	}
	if c.w == nil {
		if c.reason == proto.SkipIncomplete && c.announced {
			s.deps.fin.skip(c.id, c.reason)
		}
		return
	}
	// Cut at its own start, as when the player names the next track at
	// once, the take holds nothing: it is skipped, with nothing to keep.
	if played == 0 {
		s.dropWriter(c)
		if c.reason == "" {
			s.deps.fin.skip(c.id, proto.SkipIncomplete)
		}
		return
	}
	path := c.w.Path()
	err := c.w.Close()
	if err != nil && s.reopen(c, err) {
		err = c.w.Close()
	}
	if err != nil {
		// The end of a take, still held in memory, did not fit on the
		// disk: the file misses it, and nothing more can be recorded.
		if s.outOfRoom(err) {
			c.w = nil
			_ = os.Remove(path)
			if c.reason == "" {
				s.deps.fin.skip(c.id, proto.SkipIncomplete)
			}
			return
		}
		s.deps.emit(proto.EventError, proto.ErrorEvent{Code: proto.ErrorWrite, Msg: err.Error(), Denied: denied(err), Facts: s.writeFacts(c, err)})
	}
	c.w = nil
	info := c.info
	if p := s.covers[info.ArtURL]; p != "" {
		info.ArtURL = coverURL(p)
	}
	s.deps.fin.enqueue(finishJob{
		id:        c.id,
		info:      info,
		tmp:       path,
		format:    c.format,
		played:    played,
		length:    c.length,
		partial:   c.partial,
		rejected:  c.reason,
		pauseFade: c.pauseFade,
		lowVolume: c.lowVolume,
		muted:     c.muted,
		list:      s.deps.list,
		ended:     time.Now(),
	})
	if s.opts.SingleTrack {
		s.stop = stopGraceful
	}
}

// pauseFloor is the earliest frame a pause may still cut out of the ring.
func (s *Session) pauseFloor() int64 {
	r := s.ring
	floor := r.End() - s.ms(lateNotifyMs)
	if c := s.cur; c != nil {
		floor = maxInt(floor, maxInt(c.drained, c.start))
	}
	if p := s.pend; p != nil {
		floor = maxInt(floor, p.lo)
		if p.kind != changeFirst {
			// A frame of the silence a pause runs into is left at the
			// start of the search: it was the gap between the two
			// tracks, and the search finds the cut in it.
			floor = maxInt(floor, p.lo+s.frame)
		}
	}
	return maxInt(floor, r.Start())
}

// trimPause handles a Paused notification that came after the audio
// stopped: the silence already captured is cut back to its first frame,
// as far back as lateNotifyMs.
//
// A Paused later than that, as some media sessions tell it on Windows,
// leaves the silence before in the take: the take is not saved, as it was
// when such a status came as a seek, and its audio is held for
// track.keep. Its end moves by the silence left, so the next track is
// still cut where it starts. A silence that began in the last mutedEdge
// of the track, or with no length known, may be the end of the track or
// of the queue: it is cut as before.
func (s *Session) trimPause() {
	if s.ring == nil {
		return
	}
	r, c := s.ring, s.cur
	end, floor, from := r.End(), s.pauseFloor(), r.Start()
	if c != nil {
		from = maxInt(from, c.start)
	}
	left := s.trim(r, floor, from, s.silenceDB)
	if c == nil || c.length <= 0 || floor != end-s.ms(lateNotifyMs) || left < s.ms(pauseRunMs) {
		return
	}
	if floor-left == r.Start() && r.Start() > c.start {
		// The silence began before what the ring holds: the frames at
		// zero counted as they came in say how long it is.
		left = maxInt(left, s.zeroRun-(end-floor))
	}
	if floor-left >= c.origin+c.length-s.ms(mutedEdge.Milliseconds()) {
		return
	}
	c.length += left
	if c.ghost || c.provisional || c.reason != "" {
		return
	}
	f := r.Format()
	s.deps.log.Infof("%q: the player said paused %d ms after the sound stopped, so the first %d ms of the silence stay in the take: this take is not saved", c.info.Title, f.MsFromFrames(left+end-floor), f.MsFromFrames(left))
	c.reason = proto.SkipLatePause
	if c.announced {
		s.deps.fin.skip(c.id, c.reason)
	}
}

// checkSeam looks at the last pause cut out, once the ring holds
// seamSideMs past it. If the player's fades meet there, a dip that is
// heard, the take is saved marked " (pause fade)"; a player that does not
// fade leaves no mark. A cut outside the take, or during a track change,
// is let go.
func (s *Session) checkSeam() {
	at := s.seam
	if at == 0 || s.ring.End() < at+s.ms(seamSideMs) {
		return
	}
	s.seam = 0
	c := s.cur
	limit := s.deps.values().Float(settings.RecorderPauseFadeDb)
	if limit <= 0 || c == nil || c.ghost || c.provisional || c.awaitStart || c.reason != "" || s.pend != nil || at-s.ms(seamSideMs) < c.start {
		return
	}
	dip, faded := fadedSeam(s.ring, at, limit)
	if !faded {
		s.deps.log.Debugf("%q: a pause was cut out at %d ms, %.0f dB under the music", c.info.Title, s.ring.Format().MsFromFrames(at), dip)
		return
	}
	s.deps.log.Infof("%q: the player faded out and in around a pause, %.0f dB under the music where it was cut; the file is marked (pause fade)", c.info.Title, dip)
	c.pauseFade = true
}

// reject ends c before its end: it is not saved, but the audio it has is
// held for track.keep. A take nobody saw start is only dropped.
func (s *Session) reject(c *segment) {
	if c.w == nil {
		// No file to keep: a track whose file could not be opened is
		// still said to be skipped.
		s.closeSegment(c, s.ring.End())
		return
	}
	if !c.announced {
		s.dropWriter(c)
		return
	}
	if c.reason == "" {
		c.reason = proto.SkipIncomplete
		s.deps.fin.skip(c.id, c.reason)
	}
	s.write(c, c.drained, s.ring.End())
	s.closeSegment(c, s.ring.End())
}
