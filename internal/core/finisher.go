package core

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/spytify/spytify/internal/core/naming"
	"github.com/spytify/spytify/internal/crash"
	"github.com/spytify/spytify/internal/encode"
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/openfiles"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/internal/settings"
	"github.com/spytify/spytify/internal/tag"
	"github.com/spytify/spytify/pkg/proto"
)

// A track that played this much less than its declared length was cut
// short (a skip, a seek, a stop) and is not kept.
const completeToleranceMs = 2000

type finishJob struct {
	id      string
	info    meta.TrackInfo
	tmp     string
	format  pcm.Format
	played  int64
	length  int64
	partial bool
	// rejected is why the take was skipped, when the session already did
	// or once it is held: the file is not made, but the audio is held for
	// track.keep.
	rejected proto.SkipReason
	// keep saves a held take after all, whatever part of it played.
	keep bool
	// suffix ends a kept take's title tag and file name: " (partial)" or
	// " (low quality)".
	suffix string
	// pauseFade is a take paused mid-track whose player faded out and in
	// around the pause: its title tag and file name end in " (pause fade)".
	pauseFade bool
	// lowVolume is a take recorded while the player's own volume was
	// under 100%: its title tag and file name end in " (low volume)".
	lowVolume bool
	// muted is a take the player went digitally silent in, mid-track: its
	// title tag and file name end in " (muted)".
	muted bool
	// cover is a held take's file cover, read while the file was there.
	cover     []byte
	coverMIME string
	// ended is when the session closed the take's temp WAV.
	ended time.Time
	// tally is the counters of the session the take is counted in, which
	// it goes on counting in after the session ends.
	tally *tally
	// list is the playlist of the session the take is from: kept after it,
	// the take goes in.
	list *playlist
}

// tally is a session's counters.
type tally struct {
	mu  sync.Mutex
	cnt proto.Counters
}

func (t *tally) get() proto.Counters {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.cnt
}

func (t *tally) add(f func(*proto.Counters)) {
	t.mu.Lock()
	f(&t.cnt)
	t.mu.Unlock()
}

// task is what the finisher was handed: a take, or a step to run once the
// takes handed over before it are done.
type task struct {
	job  *finishJob
	then func()
	// ctx ends when track.stop_encode stops the take, waiting or under way.
	ctx    context.Context
	cancel context.CancelFunc
	// running is set once the finisher takes the take up; stopped once it
	// is stopped.
	running, stopped bool
}

// finisher turns closed temp WAVs into tagged files, one at a time and in
// order, so counters and duplicate suffixes are assigned deterministically
// and one ffmpeg runs at a time. A core has one, which outlives its
// sessions: a long take goes on to its file after its session ended.
type finisher struct {
	values func() settings.Values
	ffmpeg *encode.FFmpeg
	emit   func(method string, payload any)
	log    *Logger

	queue chan *task

	mu sync.Mutex
	// idle is signalled once nothing is pending.
	idle *sync.Cond
	// pending counts the tasks handed over and not done, takes the takes
	// among them.
	pending, takes int
	// tasks are the takes on their way to their files, waiting or under
	// way, by ID: those track.stop_encode can stop.
	tasks map[string]*task
	// tally is the running session's counters, or the last one's.
	tally *tally
	// records tells whether a track is recorded, and keeps the claims of
	// the jobs handed over and the index of the files saved.
	records *records
	// advance stores the counter's next number once a file took one; full
	// stops the recording when the counter has no number left, and lost
	// when the output folder cannot be reached.
	advance func(next int64)
	full    func()
	lost    func()
	// keep holds the last take cut short or in low quality, for
	// track.keep.
	keep *keeper
}

func newFinisher(values func() settings.Values, ff *encode.FFmpeg, emit func(string, any), log *Logger) *finisher {
	f := makeFinisher(values, ff, emit, log)
	go func() {
		for t := range f.queue {
			if t.then != nil {
				t.then()
			} else {
				f.start(t)
			}
			f.done(t)
		}
	}()
	return f
}

// makeFinisher is a finisher that nothing takes the tasks of yet.
func makeFinisher(values func() settings.Values, ff *encode.FFmpeg, emit func(string, any), log *Logger) *finisher {
	f := &finisher{
		values: values,
		ffmpeg: ff,
		emit:   emit,
		log:    log,
		queue:  make(chan *task, 256),
		tasks:  map[string]*task{},
		tally:  &tally{},
	}
	SlowStep(log, "records", readingRecords, func() { f.records = openRecords(values().Path(settings.OutputDir)) })
	f.idle = sync.NewCond(&f.mu)
	return f
}

// readingRecords says the "records" step in words: the output folder's
// list of the tracks recorded there, read as the recorder starts and as a
// session begins.
const readingRecords = "reading the list of tracks recorded to the output folder"

// flawed is a take saved with a mark, a pause fade, a low volume or a mute:
// it does not make its track recorded, which can still be recorded clean.
func (j finishJob) flawed() bool { return j.pauseFade || j.lowVolume || j.muted }

// begin starts a session's counters, which its takes count in, and reads
// the index of the output folder as it is now: the session may record to
// another folder than the last. It returns the counters.
func (f *finisher) begin() *tally {
	SlowStep(f.log, "records", readingRecords, func() { f.records.reopen(f.values().Path(settings.OutputDir)) })
	t := &tally{}
	f.mu.Lock()
	f.tally = t
	f.mu.Unlock()
	return t
}

func (f *finisher) current() *tally {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tally
}

// enqueue hands a take over. One that is to be saved and comes behind
// another waits its turn, and says so.
func (f *finisher) enqueue(j finishJob) {
	// A partial take is discarded, so it does not make the track a
	// duplicate of itself, nor does a flawed one.
	if !j.partial && j.rejected == "" && !j.flawed() {
		f.records.claim(j.id, j.info)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t := &task{ctx: ctx, cancel: cancel}
	f.mu.Lock()
	if j.tally == nil {
		j.tally = f.tally
	}
	t.job = &j
	behind := f.takes > 0
	f.pending++
	f.takes++
	// A take the session rejected is only held for track.keep: it is not
	// on its way to a file.
	onItsWay := j.rejected == ""
	if onItsWay {
		f.tasks[j.id] = t
	}
	f.mu.Unlock()
	if behind && onItsWay {
		f.emit(proto.EventTrackEncoding, proto.TrackEncodingEvent{ID: j.id, Phase: proto.PhaseWaiting})
	}
	f.queue <- t
}

// then runs fn once the tasks handed over before it are done.
func (f *finisher) then(fn func()) {
	f.mu.Lock()
	f.pending++
	f.mu.Unlock()
	f.queue <- &task{then: fn}
}

// start takes t's take up, unless it was stopped as it waited.
func (f *finisher) start(t *task) {
	f.mu.Lock()
	stopped := t.stopped
	t.running = true
	f.mu.Unlock()
	if stopped {
		// stop reported it skipped.
		f.drop(*t.job)
		return
	}
	f.process(t.ctx, *t.job)
}

// done marks t done.
func (f *finisher) done(t *task) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pending--
	if t.job != nil {
		f.takes--
		if f.tasks[t.job.id] == t {
			delete(f.tasks, t.job.id)
		}
		t.cancel()
	}
	if f.pending == 0 {
		f.idle.Broadcast()
	}
}

// stop stops take id on its way to its file, waiting or under way: its
// file is not made. It reports whether the take was on its way. One that
// waits is skipped at once; one under way, by process, as soon as its
// steps see the stop.
func (f *finisher) stop(id string) bool {
	f.mu.Lock()
	t := f.tasks[id]
	if t == nil {
		f.mu.Unlock()
		return false
	}
	again := t.stopped
	t.stopped = true
	running := t.running
	f.mu.Unlock()
	if again {
		return true
	}
	t.cancel()
	if !running {
		f.log.Infof("%q: stopped as it waited, not saved", t.job.info.Title)
		f.skipJob(*t.job, proto.SkipEncodeStopped)
	}
	return true
}

// stopAll stops every take on its way to its file.
func (f *finisher) stopAll() {
	f.mu.Lock()
	ids := make([]string, 0, len(f.tasks))
	for id := range f.tasks {
		ids = append(ids, id)
	}
	f.mu.Unlock()
	for _, id := range ids {
		f.stop(id)
	}
}

// drop lets go of a take stopped before it was taken up.
func (f *finisher) drop(j finishJob) {
	os.Remove(j.tmp)
	if !j.partial && j.rejected == "" && !j.flawed() {
		f.records.release(j.info)
	}
}

// wait returns once every task handed over is done.
func (f *finisher) wait() {
	f.mu.Lock()
	for f.pending > 0 {
		f.idle.Wait()
	}
	f.mu.Unlock()
}

func (f *finisher) close() {
	f.wait()
	close(f.queue)
}

// counters are the running session's, or the last one's.
func (f *finisher) counters() proto.Counters { return f.current().get() }

func (f *finisher) addOverruns(n int64) {
	f.current().add(func(c *proto.Counters) { c.Overruns += n })
}

// skip reports a take of the running session skipped.
func (f *finisher) skip(id string, reason proto.SkipReason) {
	f.skippedIn(f.current(), proto.TrackSkippedEvent{ID: id, Reason: reason})
}

// skipped is skip with the file a track already recorded has.
func (f *finisher) skipped(ev proto.TrackSkippedEvent) {
	f.skippedIn(f.current(), ev)
}

// skipJob reports a take handed over skipped, in its session's counters.
func (f *finisher) skipJob(j finishJob, reason proto.SkipReason) {
	f.skippedIn(j.tally, proto.TrackSkippedEvent{ID: j.id, Reason: reason})
}

// skipTake is skipJob for a take the finisher read, with how long its file
// plays once kept. One not read yet says no length: what it played runs
// into the gap after the track.
func (f *finisher) skipTake(t *take, reason proto.SkipReason) {
	f.skippedIn(t.tally, proto.TrackSkippedEvent{ID: t.id, Reason: reason, RecordedMs: t.recordedMs()})
}

// skippedIn counts a take skipped in t and reports it.
func (f *finisher) skippedIn(t *tally, ev proto.TrackSkippedEvent) {
	if t == nil {
		t = f.current()
	}
	t.add(func(c *proto.Counters) {
		c.Skipped++
		if ev.Reason == proto.SkipAd {
			c.Ads++
		}
	})
	f.emit(proto.EventTrackSkipped, ev)
}

// find reports whether a track is already saved or being saved, and
// where: the session asks before it records one.
func (f *finisher) find(info meta.TrackInfo, v settings.Values) (recordedFile, bool) {
	return f.records.find(info, v)
}

func namingOptions(v settings.Values) naming.Options {
	p, _ := encode.PresetFor(v.String(settings.EncodeFormat))
	return naming.Options{
		GroupBy:         v.GroupBy(),
		Prefix:          v.Prefix(),
		Underscores:     v.Bool(settings.OutputUnderscores),
		Template:        v.String(settings.OutputTemplate),
		CounterWidth:    int(v.Int(settings.OutputCounterWidth)),
		ASCII:           v.Bool(settings.OutputAsciiFilenames),
		ArtistSeparator: v.String(settings.TagsArtistSeparator),
		Extension:       p.Extension,
	}
}

func tagOptions(v settings.Values) tag.Options {
	return tag.Options{
		ExtraToSubtitle: v.Bool(settings.TagsExtraToSubtitle),
		ArtistSeparator: v.String(settings.TagsArtistSeparator),
		CoverSize:       v.CoverSize(),
		Cover:           v.Bool(settings.TagsCover),
	}
}

func namingTrack(t tag.Track, info meta.TrackInfo) naming.Track {
	// The subtitle option moves the extra title in the tags only: the file
	// name puts it back the way the title had it.
	sep := t.SubtitleSep
	if sep == tag.SepNone {
		sep = tag.SepDash
	}
	title := tag.JoinTitle(t.Title, t.Subtitle, sep)
	artists := t.Performers
	if len(artists) == 0 {
		artists = info.Artists
	}
	return naming.Track{
		Artists:       artists,
		AlbumArtists:  t.AlbumArtists,
		Title:         title,
		Album:         t.Album,
		TrackNumber:   t.Track,
		Year:          t.Year,
		Unknown:       strings.TrimSpace(title) == "",
		FallbackStamp: "Untitled " + time.Now().Format("20060102150405"),
	}
}

// take is a job on its way to its file: what a step of process finds, for
// the steps after it.
type take struct {
	finishJob
	v       settings.Values
	o       naming.Options
	topts   tag.Options
	began   time.Time
	timings *proto.FinishTimings
	// held is set once the audio is held for track.keep, which then owns
	// the temp WAV.
	held bool
	// auto is a take cut short that autoSave saves without track.keep:
	// unlike a kept one, it is still checked for low quality.
	auto bool

	// soundStart and soundEnd are the take's first and last frames above
	// recorder.silence_db; trimStart and trimEnd are what trim keeps of it.
	soundStart, soundEnd int64
	trimStart, trimEnd   int64
	keptFrames           int64
	// scan is the temp WAV as sound read it, for an encode that fails.
	scan        wavScan
	tags        tag.Track
	counter     int64
	final, part string
	tagged      bool
}

// tagTimeout bounds the cover download and the WAV sidecar, each.
var tagTimeout = 2 * time.Minute

// process makes j's file, one step after the other. A step that reports
// false ended the job: it skipped, held or failed the take. ctx ends when
// track.stop_encode stops the take: its file is not made.
func (f *finisher) process(ctx context.Context, j finishJob) {
	defer func() {
		if j.partial || j.rejected != "" || j.flawed() {
			return
		}
		f.records.release(j.info)
	}()
	t := &take{finishJob: j}
	defer func() {
		if !t.held {
			os.Remove(j.tmp)
		}
	}()

	t.began, t.v = time.Now(), f.values()
	t.o, t.topts = namingOptions(t.v), tagOptions(t.v)
	t.timings = &proto.FinishTimings{Format: t.v.String(settings.EncodeFormat)}
	if !f.complete(t) || !f.trim(t) || !f.goodQuality(t) || f.stopped(ctx, t) {
		return
	}
	cover, cancel := context.WithTimeout(ctx, tagTimeout)
	f.fetchCover(cover, t)
	cancel()
	// No deadline on ffmpeg: a long track on a slow computer takes the time
	// it takes; encode stops only a run that stopped moving (#956), or one
	// stopped with track.stop_encode.
	if f.stopped(ctx, t) || !f.takeNumber(t) || !f.pickName(t) || !f.encode(ctx, t) {
		return
	}
	if t.timings.Format == "wav" {
		sidecar, cancel := context.WithTimeout(ctx, tagTimeout)
		defer cancel()
		f.writeSidecar(sidecar, t)
	}
	if f.stopped(ctx, t) {
		return
	}
	f.save(t)
}

// stopped reports whether track.stop_encode stopped the take, and then
// skips it: its .part file, and a WAV's sidecar, go.
func (f *finisher) stopped(ctx context.Context, t *take) bool {
	if ctx.Err() == nil {
		return false
	}
	if t.part != "" {
		os.Remove(t.part)
		os.Remove(t.part + ".json")
	}
	f.log.Infof("%q: stopped on its way to its file, not saved", t.info.Title)
	f.skipTake(t, proto.SkipEncodeStopped)
	return true
}

func msSince(t time.Time) int64 { return time.Since(t).Milliseconds() }

// tooShort reports whether frames of an item with no declared length are
// too few to be taken for a whole track: under recorder.min_take_s, as it
// cannot be told whole. A whole track is kept whatever its length.
func (t *take) tooShort(frames int64) bool {
	return t.length == 0 && !t.keep && t.format.MsFromFrames(frames) < t.minTakeMs()
}

// minTakeMs is recorder.min_take_s, in milliseconds.
func (t *take) minTakeMs() int64 { return t.v.Int(settings.RecorderMinTakeS) * 1000 }

// recordedMs is how long the take's file plays, or would once kept with
// track.keep: what trim keeps of it, or, before trim, from its first sound
// to its last with recorder.trim_silence on; all that played without, or
// with only silence.
func (t *take) recordedMs() int64 {
	frames := t.played
	switch {
	case t.keptFrames > 0:
		frames = t.keptFrames
	case t.soundEnd > t.soundStart && t.v.Bool(settings.RecorderTrimSilence):
		frames = t.soundEnd - t.soundStart
	}
	return t.format.MsFromFrames(frames)
}

// autoSave saves a take cut short as "<title> (partial)" without waiting
// for track.keep, when it played nearly all of its track, whatever the
// settings, or when recorder.auto_save_partial is on and at least
// recorder.min_take_s of it played; it reports whether it does. Any other
// take is held for track.keep.
func (f *finisher) autoSave(t *take) bool {
	playedMs := t.format.MsFromFrames(t.played)
	switch {
	case t.nearlyWhole():
		f.log.Infof("%q: %d of %d ms played, nearly whole, saved as partial", t.info.Title, playedMs, t.info.LengthMs)
	case t.v.Bool(settings.RecorderAutoSavePartial) && playedMs >= t.minTakeMs():
		f.log.Infof("%q: cut short after %d ms, saved as partial", t.info.Title, playedMs)
	default:
		return false
	}
	t.keep, t.auto, t.partial, t.rejected, t.suffix = true, true, true, "", " (partial)"
	return true
}

// A take cut short that still played nearlyWholePercent of its track's
// length, or all of it but nearlyWholeMs, is saved partial by itself: a
// track played to its end is not left to a Keep anyway press when the
// take was cut short by mistake.
const (
	nearlyWholePercent = 90
	nearlyWholeMs      = 5000
)

// nearlyWhole reports whether the take played nearly as long as its track,
// by the length the player gives it: not the take's own, which a jump
// along the track bar moves to where the track ends. An item with no
// length is never nearly whole.
func (t *take) nearlyWhole() bool {
	played, length := t.format.MsFromFrames(t.played), t.info.LengthMs
	return length > 0 && (played*100 >= length*nearlyWholePercent || length-played <= nearlyWholeMs)
}

// complete reports whether the take is to be saved. One the session
// rejected is held for track.keep, one with only silence is skipped
// whatever its length or recorder.trim_silence, one cut short is skipped
// and held, and one too short is skipped. A take cut short, moved along
// its track bar or stopped is saved partial instead when autoSave says so.
func (f *finisher) complete(t *take) bool {
	playedMs := t.format.MsFromFrames(t.played)
	heard, err := f.sound(t)
	if t.rejected != "" {
		// The session said why; a take that cannot be read is held all
		// the same, as before it was read.
		if !heard && err == nil {
			f.log.Infof("%q: only silence, nothing to keep", t.info.Title)
			return false
		}
		if err == nil && (t.rejected == proto.SkipIncomplete || t.rejected == proto.SkipSeeked) && f.autoSave(t) {
			return true
		}
		t.held = f.keep.hold(t.finishJob, t.rejected, t.recordedMs())
		return false
	}
	if err != nil {
		f.failWith(t.finishJob, proto.ErrorRead, err, readFacts(t.v.Path(settings.OutputDir), t.finishJob))
		return false
	}
	if !heard {
		f.log.Infof("%q: only silence, not kept", t.info.Title)
		f.skipTake(t, proto.SkipSilent)
		return false
	}
	if !t.keep && (t.partial || (t.length > 0 && t.played < t.length-t.format.FramesFromMs(completeToleranceMs))) {
		if f.autoSave(t) {
			return true
		}
		f.log.Infof("%q: only %d of %d ms played, not kept", t.info.Title, playedMs, t.format.MsFromFrames(t.length))
		f.skipTake(t, proto.SkipIncomplete)
		t.held = f.keep.hold(t.finishJob, proto.SkipIncomplete, t.recordedMs())
		return false
	}
	if t.tooShort(t.played) {
		f.log.Infof("%q: %d ms of an item with no length, under %d s", t.info.Title, playedMs, t.minTakeMs()/1000)
		f.skipTake(t, proto.SkipTooShort)
		return false
	}
	return true
}

// sound finds the take's first and last frames above recorder.silence_db.
// It reports false for a take that held only silence, as from a player
// muted in its own volume.
func (f *finisher) sound(t *take) (bool, error) {
	step := time.Now()
	s, e, ok, head, err := scanTrim(t.tmp, t.v.Float(settings.RecorderSilenceDb))
	t.timings.TrimMs = msSince(step)
	t.soundStart, t.soundEnd = s, e
	t.scan = wavScan{wavHead: head, bytes: -1, at: time.Now()}
	if fi, statErr := os.Stat(t.tmp); statErr == nil {
		t.scan.bytes = fi.Size()
	}
	return ok, err
}

// wavScan is the temp WAV as the finisher read it: its header, its size
// (-1 when it could not be had) and when.
type wavScan struct {
	wavHead
	bytes int64
	at    time.Time
}

// readFacts say, with no path, what was left of a take's temp WAV that
// could not be read, as it was gone when the finisher opened it (#970):
// whether the WAV and its folder are still there, how many temp WAVs the
// folder holds and how many of them another session made (another
// recorder writing to the same folder), how long ago the session closed
// the take, whether Keep anyway was saving it, whether the output folder
// was changed since the session made it, and where the output folder is.
func readFacts(root string, j finishJob) map[string]string {
	facts := map[string]string{}
	_, err := os.Stat(j.tmp)
	facts["read.wav_exists"] = yesNo(err == nil)
	dir := filepath.Dir(j.tmp)
	entries, err := os.ReadDir(dir)
	facts["read.dir_exists"] = yesNo(err == nil)
	if err == nil {
		session := j.id
		if i := strings.LastIndex(session, "-"); i > 0 {
			session = session[:i]
		}
		wavs, others := 0, 0
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".wav") {
				continue
			}
			wavs++
			if !strings.HasPrefix(e.Name(), session+"-") {
				others++
			}
		}
		facts["read.dir_wavs"] = strconv.Itoa(wavs)
		facts["read.dir_wavs_other_sessions"] = strconv.Itoa(others)
	}
	if !j.ended.IsZero() {
		facts["read.ended_ms"] = strconv.FormatInt(time.Since(j.ended).Milliseconds(), 10)
	}
	facts["read.kept"] = yesNo(j.keep)
	facts["read.output_changed"] = yesNo(filepath.Clean(dir) != filepath.Join(root, ".spytify"))
	placeFacts(root, facts)
	return facts
}

// trim keeps the take from its first sound to its last, when
// recorder.trim_silence is on. What is left may be too short to keep.
func (f *finisher) trim(t *take) bool {
	t.keptFrames = t.played
	if !t.v.Bool(settings.RecorderTrimSilence) {
		return true
	}
	t.trimStart, t.trimEnd, t.keptFrames = t.soundStart, t.soundEnd, t.soundEnd-t.soundStart
	if t.tooShort(t.keptFrames) {
		f.skipTake(t, proto.SkipTooShort)
		return false
	}
	return true
}

// goodQuality skips a take recorded too poorly for music, and holds it for
// track.keep. Low quality skips a take that nothing before skipped, or one
// autoSave would save partial, before it takes a cover, a counter number
// or a name.
func (f *finisher) goodQuality(t *take) bool {
	if (!t.keep || t.auto) && poorFormat(t.format) {
		f.log.Infof("%q: recorded at %s, too poor for music, not kept", t.info.Title, t.format)
		f.skipTake(t, proto.SkipLowQuality)
		t.held = f.keep.hold(t.finishJob, proto.SkipLowQuality, t.recordedMs())
		return false
	}
	return true
}

// fetchCover makes the take's tags, with the cover when tags.cover is on. A
// cover that cannot be had is left out.
func (f *finisher) fetchCover(ctx context.Context, t *take) {
	t.tags = tag.FromLocal(t.info, t.topts)
	if !t.topts.Cover {
		return
	}
	if t.tags.CoverURL == "" {
		f.log.Infof("%q: no cover from the player", t.info.Title)
		return
	}
	step := time.Now()
	data, mime := t.cover, t.coverMIME
	var err error
	if data == nil {
		data, mime, err = tag.FetchCover(ctx, nil, t.tags.CoverURL)
	}
	t.timings.CoverMs = msSince(step)
	if err == nil {
		t.tags.Cover, t.tags.CoverMIME = data, mime
	} else {
		f.log.Infof("%q: cover not embedded: %v", t.info.Title, err)
	}
}

// takeNumber gives the take the counter's next number, when file names
// start with it. The counter numbers the saved files in the order they
// play, from one recording to the next: it is a setting, which each file
// moves on. Past the last number its digits allow, the file is not saved
// and the recording stops, as v1's did.
func (f *finisher) takeNumber(t *take) bool {
	if t.o.Prefix != settings.PrefixCounter {
		return true
	}
	t.counter = t.v.Int(settings.OutputCounterNext)
	if limit := naming.CounterLimit(t.o.CounterWidth); t.counter > limit {
		f.fail(t.finishJob, proto.ErrorCounterFull, fmt.Errorf("the counter is past %d, the last number of %d digits: raise Counter digits or set Next counter number back", limit, t.o.CounterWidth))
		if f.full != nil {
			f.full()
		}
		return false
	}
	return true
}

// pickName makes the file's folder and picks its name. A file already
// there takes a suffix, skips the take or is replaced, as
// recorder.duplicates says.
func (f *finisher) pickName(t *take) bool {
	// A kept take's suffix, a pause fade's, a low volume's and a mute's end
	// its file name, wherever the template puts the title, and its title
	// tag.
	suffix := t.suffix
	if t.pauseFade {
		suffix += " (pause fade)"
	}
	if t.lowVolume {
		suffix += " (low volume)"
	}
	if t.muted {
		suffix += " (muted)"
	}
	nt := namingTrack(t.tags, t.info)
	nt.Suffix = suffix
	plan := naming.Build(nt, t.o)
	t.tags.Title += suffix
	root := t.v.Path(settings.OutputDir)
	dir := filepath.Join(root, plan.Dir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		f.fail(t.finishJob, proto.ErrorOutputDir, err)
		return false
	}
	name := naming.FileName(plan, t.o, t.counter, t.tags.Track)
	duplicates := t.v.Duplicates()
	if t.keep {
		// A partial file never replaces a file, nor is it skipped.
		duplicates = settings.DuplicatesSuffix
	}
	switch duplicates {
	case settings.DuplicatesSuffix:
		name = naming.FreeSuffix(dir, name, t.o.Underscores, f.records.taken)
	case settings.DuplicatesSkip:
		if path := filepath.Join(dir, name); f.records.taken(path) {
			f.skippedIn(t.tally, proto.TrackSkippedEvent{ID: t.id, Reason: proto.SkipDuplicate, Path: path})
			return false
		}
	}
	t.final = filepath.Join(dir, name)
	t.part = t.final + ".part"
	return true
}

// encode writes the take to the .part file in the output format, trimmed
// and normalized as set, with its tags and cover in the same ffmpeg run. A
// file whose tags could not be written is encoded again without them and
// saved all the same.
func (f *finisher) encode(ctx context.Context, t *take) bool {
	step := time.Now()
	job := encode.Job{
		In:          t.tmp,
		Out:         t.part,
		Format:      t.timings.Format,
		BitrateKbps: int(t.v.Int(settings.EncodeBitrateKbps)),
		Source:      t.format,
		TrimStart:   t.trimStart,
		TrimEnd:     t.trimEnd,
		Normalize:   t.v.Bool(settings.RecorderNormalize),
		TargetLUFS:  t.v.Float(settings.RecorderTargetLufs),
		Progress:    f.meter(t),
	}
	if job.Format != "wav" {
		pairs, cover, mime := tag.Embedded(t.tags, job.Format, t.topts)
		job.Tags = &encode.Tags{Metadata: pairs, Cover: cover, CoverMIME: mime}
	}
	short, err := f.ffmpeg.Encode(ctx, job)
	t.tagged = job.Tags != nil
	if err != nil && job.Tags != nil && ctx.Err() == nil && !errors.Is(err, encode.ErrStalled) {
		tagErr := err
		job.Tags, t.tagged = nil, false
		if short, err = f.ffmpeg.Encode(ctx, job); err == nil {
			f.log.Errorf("%q: tags not written: %v", t.info.Title, tagErr)
		}
	}
	t.timings.EncodeMs = msSince(step)
	if err != nil && f.stopped(ctx, t) {
		return false
	}
	if err != nil {
		os.Remove(t.part)
		facts := encodeFacts(t.v.Path(settings.OutputDir), t.part)
		inputFacts(facts, t, job, step, err)
		f.failWith(t.finishJob, proto.ErrorEncode, err, facts)
		return false
	}
	if short != nil {
		// A gain that shows as +0.0 dB left the track at its level.
		if math.Round(short.GainDB*10) > 0 {
			f.log.Infof("%q: normalized %+.1f dB; its peaks kept it %.1f dB under %g LUFS", t.info.Title, short.GainDB, short.Under(), short.TargetLUFS)
		} else {
			f.log.Infof("%q: left at its level; its peaks already reach %g dBTP, %.1f dB under %g LUFS", t.info.Title, encode.TruePeak, short.Under(), short.TargetLUFS)
		}
	}
	return true
}

// etaAfter is how long a pass runs before its speed, and so the time it
// still needs, is told.
var etaAfter = time.Second

// meter turns where ffmpeg is in t's audio into track.encoding events:
// the share of the take done, the time the pass still needs at the speed
// it went so far, and how long ffmpeg has not moved.
func (f *finisher) meter(t *take) func(encode.Progress) {
	total := time.Duration(t.format.MsFromFrames(t.keptFrames)) * time.Millisecond
	var phase proto.EncodePhase
	var began time.Time
	return func(p encode.Progress) {
		if p.Phase != phase {
			phase, began = p.Phase, time.Now()
		}
		ev := proto.TrackEncodingEvent{ID: t.id, Phase: p.Phase, StalledS: int(p.Idle / time.Second)}
		if total > 0 {
			ev.Percent = int(min(100, max(0, p.Done*100/total)))
		}
		if ran := time.Since(began); p.Done > 0 && ran >= etaAfter {
			left := max(0, time.Duration(float64(total-p.Done)*float64(ran)/float64(p.Done)))
			eta := int(math.Ceil(left.Seconds()))
			ev.EtaS = &eta
		}
		f.emit(proto.EventTrackEncoding, ev)
	}
}

// encodeFacts say, with no path, what may have kept ffmpeg from writing
// part: how long its path is, in the UTF-16 units Windows counts (a
// program not made for longer paths stops at 260), whether its folder is
// still there, where the output folder is and whether Windows guards it
// from programs it does not know, and how much memory the computer had
// left (Windows cannot start a program without it: 0xc0000142).
func encodeFacts(root, part string) map[string]string {
	facts := crash.System()
	facts["encode.part_len"] = strconv.Itoa(len(utf16.Encode([]rune(part))))
	fi, err := os.Stat(filepath.Dir(part))
	facts["encode.dir_exists"] = yesNo(err == nil && fi.IsDir())
	placeFacts(root, facts)
	return facts
}

// inputFacts say what ffmpeg was given, as it failed on temp WAVs whose
// scan had just read them whole (#936): the WAV's size when it was
// scanned and now ("gone" once removed), its frames and format as the
// scan read them, the frames trimmed to, how long after the scan ffmpeg
// started, and ffmpeg's first lines, which the error's text, keeping only
// the end, cuts. Something else changing the file between the scan and
// ffmpeg shows as two sizes; the first lines' paths are scrubbed as the
// text's are.
func inputFacts(facts map[string]string, t *take, j encode.Job, started time.Time, err error) {
	size := func(n int64) string {
		if n < 0 {
			return "unknown"
		}
		return strconv.FormatInt(n, 10)
	}
	facts["encode.wav_bytes_scan"] = size(t.scan.bytes)
	switch fi, statErr := os.Stat(j.In); {
	case statErr == nil:
		facts["encode.wav_bytes_now"] = size(fi.Size())
	case os.IsNotExist(statErr):
		facts["encode.wav_bytes_now"] = "gone"
	default:
		facts["encode.wav_bytes_now"] = "unknown"
	}
	facts["encode.wav_frames"] = strconv.FormatInt(t.scan.frames, 10)
	sf := t.scan.format
	facts["encode.wav_format"] = fmt.Sprintf("%d/%d/%d", sf.Rate, sf.Channels, sf.Sample.Bytes()*8)
	if sf.Sample == pcm.F32LE {
		facts["encode.wav_format"] += "f"
	}
	if j.TrimStart <= 0 && j.TrimEnd <= 0 {
		facts["encode.trim_start"], facts["encode.trim_end"] = "none", "none"
	} else {
		facts["encode.trim_start"] = strconv.FormatInt(j.TrimStart, 10)
		facts["encode.trim_end"] = strconv.FormatInt(j.TrimEnd, 10)
	}
	if !t.scan.at.IsZero() {
		facts["encode.scan_to_encode_ms"] = strconv.FormatInt(started.Sub(t.scan.at).Milliseconds(), 10)
	}
	var re *encode.RunError
	if errors.As(err, &re) && re.Head != "" {
		facts["encode.ffmpeg_head"] = re.Head
	}
}

// writeSidecar writes a WAV's tags beside its .part file, as WAV has no
// standard tag block. A file whose tags could not be written is saved all
// the same.
func (f *finisher) writeSidecar(ctx context.Context, t *take) {
	t.tagged = true
	step := time.Now()
	err := (tag.Writer{FFmpeg: f.ffmpeg.Path, Logf: f.log.Infof}).Write(ctx, t.part, t.timings.Format, t.tags, t.topts)
	t.timings.TagMs = msSince(step)
	if err != nil {
		f.log.Errorf("%q: tags not written: %v", t.info.Title, err)
		t.tagged = false
	}
}

// save renames the .part file, and a WAV's sidecar, to the final name, then
// counts the file and reports it saved.
func (f *finisher) save(t *take) {
	if t.timings.Format == "wav" {
		if err := openfiles.Rename(t.part+".json", t.final+".json", f.log.Infof); err != nil && !os.IsNotExist(err) {
			f.log.Errorf("%q: sidecar: %v", t.info.Title, err)
		}
	}
	if err := openfiles.Rename(t.part, t.final, f.log.Infof); err != nil {
		os.Remove(t.part)
		f.fail(t.finishJob, proto.ErrorRename, err)
		return
	}
	var size int64
	if st, err := os.Stat(t.final); err == nil {
		size = st.Size()
	}
	tl := t.tally
	if tl == nil {
		tl = f.current()
	}
	tl.add(func(c *proto.Counters) {
		c.Recorded++
		c.Bytes += size
	})
	if t.o.Prefix == settings.PrefixCounter && f.advance != nil {
		f.advance(t.counter + 1)
	}
	if !t.keep {
		// A partial file does not make the whole track a duplicate, nor
		// does a flawed one.
		if !t.flawed() {
			f.records.saved(t.v.Path(settings.OutputDir), t.info, t.final)
		}
		// The take held for track.keep goes once the next track is saved.
		f.keep.drop()
	}
	t.timings.TotalMs = msSince(t.began)
	f.log.Infof("saved %s", t.final)
	f.emit(proto.EventTrackFinished, proto.TrackFinishedEvent{
		ID:         t.id,
		Counter:    t.counter,
		Path:       t.final,
		DurationMs: t.format.MsFromFrames(t.keptFrames),
		Bytes:      size,
		Tagged:     t.tagged,
		TaggedBy:   t.tags.Source,
		Timings:    t.timings,
		Partial:    t.keep,
		PauseFade:  t.pauseFade,
		LowVolume:  t.lowVolume,
		Muted:      t.muted,
	})
}

func (f *finisher) fail(j finishJob, code proto.ErrorCode, err error) {
	f.failWith(j, code, err, nil)
}

// failWith is fail with facts for the bug tracker.
func (f *finisher) failWith(j finishJob, code proto.ErrorCode, err error, facts map[string]string) {
	f.log.Errorf("%q: %s: %v", j.info.Title, code, err)
	msg := fmt.Sprintf("%s: %v", j.info.Title, err)
	// Only once a file failed is the output folder looked at: gone with
	// its drive, nothing more can be saved, and the recording stops.
	lost := false
	if _, gone := os.Stat(f.values().Path(settings.OutputDir)); gone != nil {
		code, msg, lost = proto.ErrorOutputDir, "the output folder cannot be reached, so the recording stopped: "+msg, true
	}
	f.emit(proto.EventError, proto.ErrorEvent{Code: code, Msg: msg, Facts: facts, Denied: denied(err)})
	f.skipJob(j, proto.SkipIncomplete)
	if lost && f.lost != nil {
		f.lost()
	}
}
