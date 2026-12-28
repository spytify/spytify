package core

import (
	"github.com/spytify/spytify/internal/meta"
	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

// Silence this long while paused is the pause, not a quiet note.
const pauseRunMs = 20

// Two parts of a track that a pause or a track-bar move separates are
// never put together (#1087). The pause ends the take, which is saved only
// if it holds the whole track from its start, and is otherwise listed cut
// short, to keep by hand. When the player goes on, the rest of the track
// is another take, a part that starts where the track goes on.
//
// The pause's silence is still left out of the ring, as it was when it was
// cut out of the take: the ring holds the stream as the player plays it,
// so a track already playing, the search for the next track's start and a
// track started over while paused keep their times.

// pauseExcision cuts a pause out of the stream: while paused, every run of
// at least pauseRunMs of silent frames is cut out at the sample. The
// session sets pausing and resumed as the player's status changes; trim
// and excise do the cutting.
type pauseExcision struct {
	pausing  bool
	excising bool
	resumed  bool
	quietRun int64
}

// nextPart is the track a pause or a track-bar move ended a take of: the
// player goes on with it in another part.
type nextPart struct {
	info meta.TrackInfo
	// pos is how far into the track, in frames, the next part starts.
	pos int64
	// from is the ring frame where the last part ended: the next one
	// starts at the first sound after it.
	from int64
	// midway is a part that starts after the track's start: anything of
	// the track heard before a pause, or a move further than freshStartMs,
	// as the player tells positions.
	midway bool
}

func quietFrame(f pcm.Format, data []byte, i int, thr float64) bool {
	for c := 0; c < f.Channels; c++ {
		if v := f.SampleAt(data, i*f.Channels+c); v > thr || v < -thr {
			return false
		}
	}
	return true
}

// trim handles a Paused notification that came after the audio stopped:
// the silence already captured is cut back to its first frame, no earlier
// than floor. When the silence runs on past floor, before is how much of
// it is left there: the silent frames just before floor, back to from.
func (p *pauseExcision) trim(r *Ring, floor, from int64, silenceDB float64) (before int64) {
	f := r.Format()
	tail := r.Bytes(floor, r.End())
	thr := pow10(silenceDB / 20)
	n := len(tail) / f.FrameBytes()
	run := 0
	for i := n - 1; i >= 0 && quietFrame(f, tail, i, thr); i-- {
		run++
	}
	if n > 0 && run == n {
		head := r.Bytes(from, floor)
		for i := len(head)/f.FrameBytes() - 1; i >= 0 && quietFrame(f, head, i, thr); i-- {
			before++
		}
	}
	p.quietRun, p.excising = int64(run), false
	if int64(run) >= f.FramesFromMs(pauseRunMs) {
		r.Truncate(r.End() - int64(run))
		p.quietRun, p.excising = 0, true
	}
	return before
}

// excise filters one chunk while paused: frames of a silent run of at
// least pauseRunMs are dropped, including the start of the run that earlier
// chunks left in the ring r, no earlier than floor; everything else is kept.
func (p *pauseExcision) excise(f pcm.Format, data []byte, r *Ring, floor func() int64, silenceDB float64) []byte {
	fb := f.FrameBytes()
	n := len(data) / fb
	thr := pow10(silenceDB / 20)
	minRun := f.FramesFromMs(pauseRunMs)
	out := make([]byte, 0, len(data))
	for i := 0; i < n; i++ {
		quiet := quietFrame(f, data, i, thr)
		if p.excising {
			if quiet {
				continue
			}
			p.excising = false
			if p.resumed {
				p.pausing, p.quietRun = false, 0
				return append(out, data[i*fb:]...)
			}
		}
		out = append(out, data[i*fb:(i+1)*fb]...)
		if !quiet {
			p.quietRun = 0
			continue
		}
		p.quietRun++
		if p.quietRun >= minRun {
			inChunk := p.quietRun
			if max := int64(len(out) / fb); inChunk > max {
				inChunk = max
			}
			out = out[:len(out)-int(inChunk)*fb]
			if earlier := p.quietRun - inChunk; earlier > 0 {
				r.Truncate(maxInt(r.End()-earlier, floor()))
			}
			p.quietRun, p.excising = 0, true
		}
	}
	return out
}

// pauseFloor is the earliest frame a pause may still cut out of the ring:
// never what a take has, nor where the part after a pause starts.
func (s *Session) pauseFloor() int64 {
	r := s.ring
	floor := r.End() - s.ms(lateNotifyMs)
	if c := s.cur; c != nil {
		floor = maxInt(floor, maxInt(c.drained, c.start))
	}
	if n := s.next; n != nil {
		floor = maxInt(floor, n.from)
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
// leaves the silence before in the ring. A take recorded ended where the
// sound stopped (pauseTake); the end of one that goes on, a track already
// playing, an ad or a take not heard yet, moves by the silence left, so
// the next track is still cut where it starts. A silence that began in the
// last mutedEdge of the track, or with no length known, may be the end of
// the track or of the queue: it is cut as before.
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
}

// soundStop is where the sound stopped before the player said it paused:
// the first frame of the silence the ring ends with, when it lasts
// pauseRunMs or more, no earlier than floor; the ring's end otherwise.
func (s *Session) soundStop(floor int64) int64 {
	r := s.ring
	f := r.Format()
	floor = maxInt(floor, r.Start())
	tail := r.Bytes(floor, r.End())
	thr := pow10(s.silenceDB / 20)
	run := int64(0)
	for i := len(tail)/f.FrameBytes() - 1; i >= 0 && quietFrame(f, tail, i, thr); i-- {
		run++
	}
	if run < f.FramesFromMs(pauseRunMs) {
		return r.End()
	}
	return r.End() - run
}

// heardAt is the first frame of c above silence, written or still in the
// ring, if any was.
func (s *Session) heardAt(c *segment) (int64, bool) {
	if c.soundAt >= 0 {
		return c.soundAt, true
	}
	return s.ring.FirstAbove(maxInt(c.start, c.drained), s.silenceDB, s.block)
}

// settle cuts a change still pending, so that a pause or a move ends the
// take of the item playing. One that nothing played since it was named
// stays pending, as before a pause: its item never played, and is dropped
// if another is named, or starts once it plays. settle says whether the
// change was cut.
func (s *Session) settle() bool {
	p := s.pend
	if p == nil {
		return true
	}
	if _, ok := s.ring.FirstAbove(maxInt(p.lo, s.ring.Start()), s.silenceDB, s.block); !ok {
		return false
	}
	s.tryResolve(true)
	return true
}

// pauseTake ends the take at the pause, where the sound stopped. A take
// nothing of which was heard yet, as one paused at its start, waits for
// its first sound instead; a skipped one, as an ad, goes on. Told while
// the sound still plays, as a player that fades out or says it paused
// early does, the pause ends the take once the sound stops (pauseStopped).
func (s *Session) pauseTake() {
	if s.ring == nil || !s.settle() {
		return
	}
	c := s.cur
	if c == nil || c.ghost || c.provisional || c.reason != "" || !c.announced || c.awaitStart {
		return
	}
	if _, heard := s.heardAt(c); !heard {
		return
	}
	end := s.soundStop(maxInt(c.start, c.drained))
	if end == s.ring.End() {
		s.pauseCut, s.pauseAt = c, end
		return
	}
	// Told late, the pause's silence may be in the take already: the track
	// stopped where the frames at zero began, and goes on from there.
	stop := end
	if z := s.ring.End() - s.zeroRun; s.zeroRun > 0 && z < stop {
		stop = maxInt(z, c.start)
	}
	s.endPaused(c, end, stop)
}

// pauseStopped ends the take a pause was told in while its sound still
// played, once the sound stopped: the pause's silence is being cut out of
// the ring, and the ring ends where the sound stopped. Played again with
// no silence in between, as a stream that carries nothing while paused
// does, the take ends where the player said it paused: the sound since may
// be the player's going on, told late.
func (s *Session) pauseStopped(playing bool) {
	c := s.pauseCut
	if c == nil || (!playing && !s.excising) {
		return
	}
	s.pauseCut = nil
	if c != s.cur || s.pend != nil {
		return
	}
	end := s.soundStop(maxInt(c.start, c.drained))
	if !s.excising {
		end = maxInt(s.pauseAt, c.drained)
	}
	s.endPaused(c, end, end)
}

// endPaused ends c, paused, at end; its track stopped at stop, which is
// end unless the take holds silence already.
func (s *Session) endPaused(c *segment, end, stop int64) {
	first, _ := s.heardAt(c)
	// The track counts from its first sound, the silence before it being
	// the gap before the track: a part, from where the player went on.
	zero := maxInt(c.origin, first)
	if c.part {
		zero = c.origin
	}
	stop = maxInt(stop, zero)
	tol := c.format.FramesFromMs(completeToleranceMs)
	// The silence before the player said it paused is the pause, told late,
	// as trimPause takes it. Longer than lateNotifyMs, with the pause in the
	// track's last seconds, it is the track's own: the take ends at the
	// pause, or at the track's end, and holds the whole track.
	if c.length > 0 && s.ring.End()-stop > s.ms(lateNotifyMs) && s.ring.End()-zero >= c.length-tol {
		end = maxInt(end, min(s.ring.End(), zero+c.length))
		stop = end
	}
	// Cut short, the take is a part: it does not make its track recorded,
	// and the part after the pause is no duplicate of it.
	if c.length > 0 && stop-zero < c.length-tol {
		c.partial = true
	}
	s.deps.log.Infof("%q: paused %d ms into the track; the take ends there", c.info.Title, c.format.MsFromFrames(stop-zero))
	// Measured from the take's own sound, the next part starts after the
	// track's start as soon as anything of it was heard.
	s.endPart(c, end, stop-zero, stop > zero)
}

// endPart ends c at end, where a pause or a track-bar move left its track,
// which goes on in another part at pos, midway if after the track's start.
func (s *Session) endPart(c *segment, end, pos int64, midway bool) {
	s.write(c, c.drained, end)
	s.closeSegment(c, end)
	s.cur, s.afterPart = nil, end
	s.next = &nextPart{info: c.info, pos: maxInt(pos, 0), from: end, midway: midway}
	s.refreshState()
}

// goOn starts the next part of the track a pause or a move ended a take
// of, at its first sound. Started after the track's start, the part is
// saved only kept by hand, and the window offers to record the track from
// its start.
func (s *Session) goOn() {
	n := s.next
	if n == nil || s.cur != nil || s.pend != nil || s.ring == nil {
		return
	}
	s.next = nil
	from := maxInt(n.from, s.ring.Start())
	// What is left of the track is its last seconds, which a whole take
	// may miss: no part is made of them. The track plays on to its end, a
	// ghost, as one already playing, so the next track is cut where it
	// starts; moved along again, it goes on in a part.
	if l := s.ms(n.info.LengthMs); l > 0 && n.pos >= l-s.ms(completeToleranceMs) {
		s.cur = &segment{id: s.id + "-end", info: n.info, format: s.ring.Format(), ghost: true, part: true,
			start: from, origin: from, drained: from, length: l - n.pos, soundAt: -1}
		return
	}
	seg := s.newSegment(n.info, from)
	seg.awaitStart = true
	seg.startDeadline = s.ring.End() + s.ms(startTimeoutMs)
	seg.part, seg.partPos = true, n.pos
	seg.midway = n.midway
	seg.partial = seg.midway
	s.cur = seg
	s.refreshState()
}

// playsAgain starts the next part of the paused track before the ring
// lets go of its sound, up to need. While paused, the pause's silence is
// cut out of the ring, which fills only with sound: the player plays again
// and says so late, as a media session that is polled does (#963). The
// part starts where that sound does.
func (s *Session) playsAgain(need int64) {
	n := s.next
	if n == nil || s.cur != nil || s.pend != nil || !s.pausing {
		return
	}
	at, ok := s.firstSound(s.ring, maxInt(n.from, s.ring.Start()))
	if !ok || at >= need {
		return
	}
	s.deps.log.Infof("%q: sound while paused; the player plays again", n.info.Title)
	s.goOn()
	if c := s.cur; c != nil && c.awaitStart {
		s.tryStart(c, true)
	}
}

// onSeek follows a move along the track bar. A take that was heard ends
// there, skipped as moved, and the track goes on in another part from
// where it was moved to; one not heard yet starts there. The item's end
// moves with the position so that the next track is still cut at its own
// start.
func (s *Session) onSeek(posMs, at int64) {
	if posMs < 0 || s.ring == nil {
		return
	}
	pos := s.ms(posMs)
	if !s.settle() {
		// Nothing of the item named played yet: its take starts where it
		// was moved to.
		s.pend.pos = pos
		return
	}
	c := s.cur
	if c == nil {
		if s.next != nil {
			s.next.pos, s.next.midway = pos, pos > s.ms(freshStartMs)
		}
		return
	}
	if c.ghost && c.part {
		s.cur = nil
		s.next = &nextPart{info: c.info, pos: pos, from: maxInt(at, c.start), midway: pos > s.ms(freshStartMs)}
		if s.status != meta.Paused {
			s.goOn()
		}
		return
	}
	if c.ghost || c.provisional || c.reason != "" {
		if c.length > 0 && c.info.LengthMs > 0 {
			c.length = maxInt(at-c.start, 0) + c.format.FramesFromMs(max(0, c.info.LengthMs-posMs))
		}
		return
	}
	if !c.announced || c.awaitStart {
		c.part, c.partPos = true, pos
		c.midway = pos > s.ms(freshStartMs)
		c.partial = c.midway
		s.refreshState()
		return
	}
	s.deps.log.Infof("%q: playback jumped to %d ms, this take is not saved", c.info.Title, posMs)
	c.reason = proto.SkipSeeked
	s.deps.fin.skip(c.id, c.reason)
	s.endPart(c, maxInt(at, c.drained), pos, pos > s.ms(freshStartMs))
	if s.status != meta.Paused {
		s.goOn()
	}
}
