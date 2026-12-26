package core

import "github.com/spytify/spytify/internal/pcm"

const (
	// Silence this long while paused is the pause, not a quiet note.
	pauseRunMs = 20
	// Where a pause was cut out, the 10 ms on each side of the cut are
	// measured against the music this far away on that side; the dip that
	// makes the player's fades is recorder.pause_fade_db. In a real take
	// its five fades measured 31 to 36 dB at the cut; a cut with no fade
	// measures under 5.
	seamSideMs = 300
)

// pauseExcision cuts a pause out of the stream: while paused, every run of
// at least pauseRunMs of silent frames is cut out at the sample, so a pause
// leaves no hole. A player that fades out and in leaves its fades on each
// side of the cut; fadedSeam finds them. The session sets pausing and
// resumed as the player's status changes; trim and excise do the cutting.
type pauseExcision struct {
	pausing  bool
	excising bool
	resumed  bool
	quietRun int64
	// seam is the ring frame where sound came back after the last cut,
	// until the session looks at it; 0 when there is none. A cut at the
	// ring's first frame has nothing before it to look at.
	seam int64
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
			p.seam = r.End() + int64(len(out)/fb)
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

// fadedSeam reports whether the audio falls into seam, where a pause was
// cut out, and rises out of it, as a player's fade-out and fade-in do: the
// 10 ms on each side of the cut are limitDB or more under the music on
// that side, seamSideMs away. The ring must still hold that much on each
// side.
func fadedSeam(r *Ring, seam int64, limitDB float64) (dipDB float64, faded bool) {
	ms := r.Format().FramesFromMs
	side, win := ms(seamSideMs), ms(10)
	if seam-side < r.Start() || seam+side > r.End() {
		return 0, false
	}
	out := r.MedianRMS(seam-side, seam-side/2, win) - r.RMS(seam-win, seam)
	in := r.MedianRMS(seam+side/2, seam+side, win) - r.RMS(seam, seam+win)
	dipDB = min(out, in)
	return dipDB, dipDB >= limitDB
}
