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
}

// finisher turns closed temp WAVs into tagged files, one at a time and in
// order, so counters and duplicate suffixes are assigned deterministically.
type finisher struct {
	values func() settings.Values
	ffmpeg *encode.FFmpeg
	emit   func(method string, payload any)
	log    *Logger

	jobs chan finishJob
	wg   sync.WaitGroup

	mu  sync.Mutex
	cnt proto.Counters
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
	v := values()
	f := &finisher{
		values:  values,
		ffmpeg:  ff,
		emit:    emit,
		log:     log,
		jobs:    make(chan finishJob, 256),
		records: openRecords(v.Path(settings.OutputDir)),
	}
	go func() {
		for j := range f.jobs {
			f.process(j)
		}
	}()
	return f
}

// flawed is a take saved with a mark, a pause fade, a low volume or a mute:
// it does not make its track recorded, which can still be recorded clean.
func (j finishJob) flawed() bool { return j.pauseFade || j.lowVolume || j.muted }

func (f *finisher) enqueue(j finishJob) {
	// A partial take is discarded, so it does not make the track a
	// duplicate of itself, nor does a flawed one.
	if !j.partial && j.rejected == "" && !j.flawed() {
		f.records.claim(j.id, j.info)
	}
	f.wg.Add(1)
	f.jobs <- j
}

func (f *finisher) wait() { f.wg.Wait() }

func (f *finisher) close() {
	f.wg.Wait()
	close(f.jobs)
}

func (f *finisher) counters() proto.Counters {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cnt
}

func (f *finisher) addOverruns(n int64) {
	f.mu.Lock()
	f.cnt.Overruns += n
	f.mu.Unlock()
}

func (f *finisher) skip(id string, reason proto.SkipReason) {
	f.skipped(proto.TrackSkippedEvent{ID: id, Reason: reason})
}

// skipped counts a take skipped and reports it, with the file a track
// already recorded has.
func (f *finisher) skipped(ev proto.TrackSkippedEvent) {
	f.mu.Lock()
	f.cnt.Skipped++
	if ev.Reason == proto.SkipAd {
		f.cnt.Ads++
	}
	f.mu.Unlock()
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
	// auto is a take cut short that recorder.auto_save_partial saves
	// without track.keep: unlike a kept one, it is still checked for low
	// quality.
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
// false ended the job: it skipped, held or failed the take.
func (f *finisher) process(j finishJob) {
	defer f.wg.Done()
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
	if !f.complete(t) || !f.trim(t) || !f.goodQuality(t) {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), tagTimeout)
	f.fetchCover(ctx, t)
	cancel()
	// No deadline on ffmpeg: a long track on a slow computer takes the time
	// it takes; encode stops only a run that stopped moving (#956).
	if !f.takeNumber(t) || !f.pickName(t) || !f.encode(context.Background(), t) {
		return
	}
	if t.timings.Format == "wav" {
		ctx, cancel := context.WithTimeout(context.Background(), tagTimeout)
		defer cancel()
		f.writeSidecar(ctx, t)
	}
	f.save(t)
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

// autoSave saves a take cut short as "<title> (partial)" without waiting
// for track.keep, when recorder.auto_save_partial is on and at least
// recorder.min_take_s of it played; it reports whether it does. A shorter
// take is held for track.keep, as with the setting off.
func (f *finisher) autoSave(t *take) bool {
	if !t.v.Bool(settings.RecorderAutoSavePartial) || t.format.MsFromFrames(t.played) < t.minTakeMs() {
		return false
	}
	f.log.Infof("%q: cut short after %d ms, saved as partial", t.info.Title, t.format.MsFromFrames(t.played))
	t.keep, t.auto, t.partial, t.rejected, t.suffix = true, true, true, "", " (partial)"
	return true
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
		t.held = f.keep.hold(t.finishJob, t.rejected)
		return false
	}
	if err != nil {
		f.failWith(t.finishJob, proto.ErrorRead, err, readFacts(t.v.Path(settings.OutputDir), t.finishJob))
		return false
	}
	if !heard {
		f.log.Infof("%q: only silence, not kept", t.info.Title)
		f.skip(t.id, proto.SkipSilent)
		return false
	}
	if !t.keep && (t.partial || (t.length > 0 && t.played < t.length-t.format.FramesFromMs(completeToleranceMs))) {
		if f.autoSave(t) {
			return true
		}
		f.log.Infof("%q: only %d of %d ms played, not kept", t.info.Title, playedMs, t.format.MsFromFrames(t.length))
		f.skip(t.id, proto.SkipIncomplete)
		t.held = f.keep.hold(t.finishJob, proto.SkipIncomplete)
		return false
	}
	if t.tooShort(t.played) {
		f.log.Infof("%q: %d ms of an item with no length, under %d s", t.info.Title, playedMs, t.minTakeMs()/1000)
		f.skip(t.id, proto.SkipTooShort)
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
		f.skip(t.id, proto.SkipTooShort)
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
		f.skip(t.id, proto.SkipLowQuality)
		t.held = f.keep.hold(t.finishJob, proto.SkipLowQuality)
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
			f.skipped(proto.TrackSkippedEvent{ID: t.id, Reason: proto.SkipDuplicate, Path: path})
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
	f.mu.Lock()
	f.cnt.Recorded++
	f.cnt.Bytes += size
	f.mu.Unlock()
	if t.o.Prefix == settings.PrefixCounter && f.advance != nil {
		f.advance(t.counter + 1)
	}
	if !t.keep {
		// A partial file does not make the whole track a duplicate, nor
		// does a flawed one.
		if !t.flawed() {
			f.records.saved(t.info, t.final)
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
	f.skip(j.id, proto.SkipIncomplete)
	if lost && f.lost != nil {
		f.lost()
	}
}
