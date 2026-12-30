// Package encode runs ffmpeg on a closed track: trim, loudness
// normalisation and encoding to the output format. It is the only place
// spytify shells out to ffmpeg for audio.
package encode

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

// Preset is the container and codec of an output format.
type Preset struct {
	Format    string
	Extension string
	Muxer     string
	Encoder   string
	Lossy     bool
}

var presets = map[string]Preset{
	"mp3":  {Format: "mp3", Extension: "mp3", Muxer: "mp3", Encoder: "libmp3lame", Lossy: true},
	"aac":  {Format: "aac", Extension: "m4a", Muxer: "ipod", Encoder: "aac", Lossy: true},
	"flac": {Format: "flac", Extension: "flac", Muxer: "flac", Encoder: "flac"},
	"wav":  {Format: "wav", Extension: "wav", Muxer: "wav"},
}

// PresetFor returns the preset of encode.format.
func PresetFor(format string) (Preset, bool) {
	p, ok := presets[format]
	return p, ok
}

// Job is one encode: a temp WAV in, the final format out.
type Job struct {
	In          string
	Out         string
	Format      string
	BitrateKbps int
	Source      pcm.Format
	// TrimStart and TrimEnd select frames [TrimStart, TrimEnd) of the
	// input; TrimEnd 0 means to the end.
	TrimStart  int64
	TrimEnd    int64
	Normalize  bool
	TargetLUFS float64
	// Tags, when set, are written in the same run as the audio, as
	// tag.Writer writes them into a file already encoded: MP3 gets ID3v2.3,
	// FLAC Vorbis comments, AAC MP4 atoms. WAV takes none.
	Tags *Tags
	// Progress, when set, is told where each run is in the audio: as it
	// starts, then every progressEvery until it ends, never after.
	Progress func(Progress)
}

// Progress is where an ffmpeg run of a job is in the audio.
type Progress struct {
	// Phase is the run: the loudness pass, or the encode.
	Phase proto.EncodePhase
	// Done is how far into the audio ffmpeg went.
	Done time.Duration
	// Idle is how long ago Done last moved.
	Idle time.Duration
}

// progressEvery is how often a run reports where it is.
var progressEvery = 500 * time.Millisecond

// report is j.Progress for the runs of phase, nil without it.
func (j Job) report(phase proto.EncodePhase) func(Progress) {
	if j.Progress == nil {
		return nil
	}
	return func(p Progress) {
		p.Phase = phase
		j.Progress(p)
	}
}

func (j Job) trimFilter() string {
	if j.TrimStart <= 0 && j.TrimEnd <= 0 {
		return ""
	}
	f := "atrim=start_sample=" + strconv.FormatInt(j.TrimStart, 10)
	if j.TrimEnd > 0 {
		f += ":end_sample=" + strconv.FormatInt(j.TrimEnd, 10)
	}
	return f + ",asetpts=PTS-STARTPTS"
}

// FileRate is the rate a file of a source at rate is written at: the
// source's, up to 48 kHz. Above it, as an output device set to 88.2 or
// 96 kHz delivers, it is the rate the source's divides into: the music
// holds nothing above 22 kHz, MP3 has no higher rate, and the file is
// smaller.
func FileRate(rate int) int {
	switch {
	case rate <= 48000:
		return rate
	case rate%44100 == 0:
		return 44100
	}
	return 48000
}

// flacBlock is the samples a FLAC block holds. Untold, ffmpeg makes the
// first audio frame the encoder gets the block size of the whole file:
// the end of a packet it read, once the trim starts inside one. A trim
// that leaves a packet a few samples made blocks as short as 16 samples, a
// file nearly twice as large, and under 16 the encoder failed to open:
// "Could not open encoder before EOF" (#936). 4096 is the block ffmpeg
// read a 44.1 or 48 kHz WAV in, so an untrimmed take is written as before.
const flacBlock = 4096

// resample converts to rate with a longer filter than ffmpeg's default,
// which rolls off from 20 kHz: this one stays flat up to 22 kHz.
func resample(rate int) string {
	return "aresample=" + strconv.Itoa(rate) + ":filter_size=256:phase_shift=20:cutoff=0.99"
}

// Encode runs the job. Normalisation measures the track with loudnorm,
// then applies one gain to the whole of it (see loudness.gain), so it is
// never compressed. The gain is not loudnorm's own: even with linear=true,
// loudnorm compresses and limits a track whose loudness range is over its
// LRA, or whose true peak the gain would take over its TP. A track its
// peaks keep under the target comes back as a Shortfall, nil otherwise.
func (f *FFmpeg) Encode(ctx context.Context, j Job) (*Shortfall, error) {
	p, ok := presets[j.Format]
	if !ok {
		return nil, fmt.Errorf("encode: unknown format %q", j.Format)
	}
	rate := FileRate(j.Source.Rate)
	var filters []string
	if t := j.trimFilter(); t != "" {
		filters = append(filters, t)
	}
	var short *Shortfall
	if j.Normalize {
		ln, err := f.measure(ctx, j, filters)
		if err != nil {
			return nil, err
		}
		if ln != nil {
			g := ln.gain(j.TargetLUFS)
			if g != 0 {
				filters = append(filters, "volume="+num(g)+"dB")
			}
			if s := (Shortfall{InputLUFS: ln.I, GainDB: g, TargetLUFS: j.TargetLUFS}); s.Under() > reachedLU {
				short = &s
			}
		}
	}
	if rate != j.Source.Rate {
		filters = append(filters, resample(rate))
	}

	tags := j.Tags
	if p.Format == "wav" {
		tags = nil
	}
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-i", j.In}
	if tags != nil && tags.Cover != nil {
		cover, err := coverFile(filepath.Dir(j.In), tags.Cover, tags.CoverMIME)
		if err != nil {
			return nil, err
		}
		defer os.Remove(cover)
		args = append(args, "-i", cover, "-map_metadata", "-1", "-map", "0:a", "-map", "1:0", "-c:v", "copy", "-disposition:v:0", "attached_pic")
		if p.Format != "aac" {
			args = append(args, "-metadata:s:v", "title=Album cover", "-metadata:s:v", "comment=Cover (front)")
		}
	} else {
		args = append(args, "-map_metadata", "-1", "-vn")
	}
	if len(filters) > 0 {
		args = append(args, "-af", strings.Join(filters, ","))
	}
	args = append(args, "-ar", strconv.Itoa(rate))
	switch p.Format {
	case "mp3":
		// ID3v2.3, whose cover Windows' Explorer and Media Player show,
		// when tagged; no tag otherwise.
		id3 := "0"
		if tags != nil {
			id3 = "3"
		}
		args = append(args, "-c:a", p.Encoder, "-b:a", strconv.Itoa(j.BitrateKbps)+"k", "-write_xing", "1", "-id3v2_version", id3, "-write_id3v1", "0")
	case "aac":
		args = append(args, "-c:a", p.Encoder, "-b:a", strconv.Itoa(j.BitrateKbps)+"k", "-movflags", "+faststart")
	case "flac":
		if j.Source.Sample == pcm.F32LE {
			args = append(args, "-c:a", "flac", "-sample_fmt", "s32", "-bits_per_raw_sample:a", "24")
		} else {
			args = append(args, "-c:a", "flac", "-sample_fmt", "s16")
		}
		args = append(args, "-frame_size:a", strconv.Itoa(flacBlock))
	case "wav":
		if j.Source.Sample == pcm.F32LE {
			args = append(args, "-c:a", "pcm_f32le")
		} else {
			args = append(args, "-c:a", "pcm_s16le")
		}
	}
	if tags != nil {
		for _, kv := range tags.Metadata {
			args = append(args, "-metadata", kv)
		}
	}
	args = append(args, "-f", p.Muxer, j.Out)
	if _, err := f.run(ctx, "ffmpeg", args, j.report(proto.PhaseEncode)); err != nil {
		return nil, err
	}
	return short, nil
}
