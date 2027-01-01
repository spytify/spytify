package encode

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spytify/spytify/internal/pcm"
	"github.com/spytify/spytify/pkg/proto"
)

// Characterization: the ffmpeg runs Encode makes, argument by argument,
// for each format, sample type, rate, trim, tags, cover and loudness, as
// main runs them. ffmpeg is the scripted fake: IN, OUT and COVER stand for
// the job's input, its output and the cover Encode writes beside the input.
func TestEncodeRunsFFmpegWithTheseArguments(t *testing.T) {
	f48 := pcm.Format{Rate: 48000, Channels: 2, Sample: pcm.F32LE}
	f44 := pcm.Format{Rate: 44100, Channels: 2, Sample: pcm.S16LE}
	f96 := pcm.Format{Rate: 96000, Channels: 2, Sample: pcm.F32LE}
	f88 := pcm.Format{Rate: 88200, Channels: 2, Sample: pcm.F32LE}
	jpeg, png := []byte("a JPEG"), []byte("a PNG")
	const loudness = "-nostdin -hide_banner -i IN -af loudnorm=I=-14:TP=-1.5:LRA=11:print_format=json -f null -"
	for _, c := range []struct {
		name string
		// job is the job; Encode gets it with its In and Out set, unless
		// goneDir puts its input in a folder that does not exist.
		job      Job
		goneDir  bool
		loudnorm string
		fail     string
		// loudness and encode are the two runs' arguments, after run's
		// own; "" for a run that is not made.
		loudness, encode string
		short            *Shortfall
		// err is the error's text, errIs what it is.
		err   string
		errIs error
	}{
		// Each format's codec.
		{
			name:   "mp3",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 0 -write_id3v1 0 -f mp3 OUT",
		}, {
			name:   "mp3 at 128 kbps from 16-bit 44.1 kHz",
			job:    Job{Format: "mp3", BitrateKbps: 128, Source: f44},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 44100 -c:a libmp3lame -b:a 128k -write_xing 1 -id3v2_version 0 -write_id3v1 0 -f mp3 OUT",
		}, {
			// today: no bitrate is passed on as 0k; the settings only
			// offer 128 to 320.
			name:   "mp3 with no bitrate",
			job:    Job{Format: "mp3", Source: f48},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a libmp3lame -b:a 0k -write_xing 1 -id3v2_version 0 -write_id3v1 0 -f mp3 OUT",
		}, {
			name:   "aac",
			job:    Job{Format: "aac", BitrateKbps: 256, Source: f48},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a aac -b:a 256k -movflags +faststart -f ipod OUT",
		}, {
			name:   "flac from float, no bitrate",
			job:    Job{Format: "flac", BitrateKbps: 320, Source: f48},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:   "flac from 16-bit",
			job:    Job{Format: "flac", Source: f44},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 44100 -c:a flac -sample_fmt s16 -frame_size:a 4096 -f flac OUT",
		}, {
			name:   "wav from float",
			job:    Job{Format: "wav", BitrateKbps: 320, Source: f48},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a pcm_f32le -f wav OUT",
		}, {
			name:   "wav from 16-bit",
			job:    Job{Format: "wav", Source: f44},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 44100 -c:a pcm_s16le -f wav OUT",
		},

		// Tags and covers.
		{
			name:   "mp3 tagged",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48, Tags: &Tags{Metadata: []string{"title=Ça plane", "artist=Zoë & Guest"}}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 3 -write_id3v1 0 -metadata 'title=Ça plane' -metadata 'artist=Zoë & Guest' -f mp3 OUT",
		}, {
			name:   "mp3 with empty tags gets an ID3v2.3 header",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48, Tags: &Tags{}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 3 -write_id3v1 0 -f mp3 OUT",
		}, {
			name:   "mp3 tagged with a JPEG cover",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: jpeg, CoverMIME: "image/jpeg"}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.jpg -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -metadata:s:v 'title=Album cover' -metadata:s:v 'comment=Cover (front)' -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 3 -write_id3v1 0 -metadata title=Song -f mp3 OUT",
		}, {
			name:   "mp3 with a PNG cover and no metadata",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48, Tags: &Tags{Cover: png, CoverMIME: "image/png"}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.png -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -metadata:s:v 'title=Album cover' -metadata:s:v 'comment=Cover (front)' -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 3 -write_id3v1 0 -f mp3 OUT",
		}, {
			name:   "mp3 with a cover of no type, written as a JPEG",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48, Tags: &Tags{Cover: jpeg}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.jpg -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -metadata:s:v 'title=Album cover' -metadata:s:v 'comment=Cover (front)' -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 3 -write_id3v1 0 -f mp3 OUT",
		}, {
			name:   "aac tagged with a cover, which gets no title or comment",
			job:    Job{Format: "aac", BitrateKbps: 256, Source: f48, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: jpeg, CoverMIME: "image/jpeg"}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.jpg -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -ar 48000 -c:a aac -b:a 256k -movflags +faststart -metadata title=Song -f ipod OUT",
		}, {
			name:   "aac tagged",
			job:    Job{Format: "aac", BitrateKbps: 256, Source: f48, Tags: &Tags{Metadata: []string{"title=Song", "album=Album"}}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a aac -b:a 256k -movflags +faststart -metadata title=Song -metadata album=Album -f ipod OUT",
		}, {
			name:   "flac tagged with a GIF cover, written as a JPEG",
			job:    Job{Format: "flac", Source: f48, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: jpeg, CoverMIME: "image/gif"}},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.jpg -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -metadata:s:v 'title=Album cover' -metadata:s:v 'comment=Cover (front)' -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -metadata title=Song -f flac OUT",
		}, {
			// WAV drops the tags before the cover is written, so a folder
			// a cover could not be written to does not matter, and before
			// the metadata.
			name:    "wav drops the tags and the cover",
			job:     Job{Format: "wav", Source: f48, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: jpeg, CoverMIME: "image/jpeg"}},
			goneDir: true,
			encode:  "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a pcm_f32le -f wav OUT",
		},

		// Trim and rate.
		{
			name:   "trimmed at the start",
			job:    Job{Format: "flac", Source: f48, TrimStart: 441},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af atrim=start_sample=441,asetpts=PTS-STARTPTS -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:   "trimmed at the end",
			job:    Job{Format: "flac", Source: f48, TrimEnd: 40000},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af atrim=start_sample=0:end_sample=40000,asetpts=PTS-STARTPTS -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:   "96 kHz trimmed at both ends",
			job:    Job{Format: "flac", Source: f96, TrimStart: 441, TrimEnd: 40000},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af atrim=start_sample=441:end_sample=40000,asetpts=PTS-STARTPTS,aresample=48000:filter_size=256:phase_shift=20:cutoff=0.99 -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:   "88.2 kHz",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f88},
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af aresample=44100:filter_size=256:phase_shift=20:cutoff=0.99 -ar 44100 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 0 -write_id3v1 0 -f mp3 OUT",
		},

		// Loudness.
		{
			name:     "normalized, raised to the target",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-20.00", "-10.00"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af volume=6dB -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:     "normalized, raised as far as its peaks allow",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-20.00", "-4.00"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af volume=2.5dB -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
			short:    &Shortfall{InputLUFS: -20, GainDB: 2.5, TargetLUFS: -14},
		}, {
			name:     "normalized, lowered",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-9.00", "-0.50"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af volume=-5dB -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:     "normalized, at the target",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-14.00", "-3.00"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:     "normalized, peak over -1.5 dBTP, not lowered",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-20.00", "-0.50"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
			short:    &Shortfall{InputLUFS: -20, GainDB: 0, TargetLUFS: -14},
		}, {
			name:     "normalized, 0.1 LU under counts as reached",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-14.10", "-1.50"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:     "normalized, 0.2 LU under is short",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-14.20", "-1.50"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
			short:    &Shortfall{InputLUFS: -14.2, GainDB: 0, TargetLUFS: -14},
		}, {
			name:     "normalized, silence",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-inf", "-inf"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:     "normalized to -23.5 LUFS",
			job:      Job{Format: "mp3", BitrateKbps: 320, Source: f48, Normalize: true, TargetLUFS: -23.5},
			loudnorm: loudnormReport("-20.00", "-1.00"),
			loudness: "-nostdin -hide_banner -i IN -af loudnorm=I=-23.5:TP=-1.5:LRA=11:print_format=json -f null -",
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af volume=-3.5dB -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 0 -write_id3v1 0 -f mp3 OUT",
		}, {
			// The loudness pass measures the trimmed track at its own
			// rate; the gain comes after the trim and before the
			// resampling.
			name:     "normalized, trimmed and at 96 kHz",
			job:      Job{Format: "flac", Source: f96, TrimStart: 441, TrimEnd: 40000, Normalize: true, TargetLUFS: -14},
			loudnorm: loudnormReport("-20.00", "-10.00"),
			loudness: "-nostdin -hide_banner -i IN -af atrim=start_sample=441:end_sample=40000,asetpts=PTS-STARTPTS,loudnorm=I=-14:TP=-1.5:LRA=11:print_format=json -f null -",
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -af atrim=start_sample=441:end_sample=40000,asetpts=PTS-STARTPTS,volume=6dB,aresample=48000:filter_size=256:phase_shift=20:cutoff=0.99 -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -f flac OUT",
		}, {
			name:     "normalized and tagged with a cover",
			job:      Job{Format: "mp3", BitrateKbps: 320, Source: f48, Normalize: true, TargetLUFS: -14, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: jpeg, CoverMIME: "image/jpeg"}},
			loudnorm: loudnormReport("-20.00", "-10.00"),
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.jpg -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -metadata:s:v 'title=Album cover' -metadata:s:v 'comment=Cover (front)' -af volume=6dB -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 3 -write_id3v1 0 -metadata title=Song -f mp3 OUT",
		},

		// Failures.
		{
			name: "unknown format",
			job:  Job{Format: "ogg", Source: f48, Normalize: true, TargetLUFS: -14},
			err:  `encode: unknown format "ogg"`,
		}, {
			name:     "the loudness pass fails",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			fail:     "loudness",
			loudness: loudness,
			err:      "encode: loudness pass: exit status 1: fake: first line\nfake failure",
		}, {
			name:     "the loudness report is unreadable",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14},
			loudnorm: "no report",
			loudness: loudness,
			err:      "encode: no loudness report in ffmpeg output",
		}, {
			name:   "the encode fails",
			job:    Job{Format: "mp3", BitrateKbps: 320, Source: f48},
			fail:   "encode",
			encode: "-nostdin -hide_banner -loglevel error -y -i IN -map_metadata -1 -vn -ar 48000 -c:a libmp3lame -b:a 320k -write_xing 1 -id3v2_version 0 -write_id3v1 0 -f mp3 OUT",
			err:    "ffmpeg: exit status 1: fake: first line\nfake failure",
		}, {
			name:     "the encode of a short track fails: no shortfall",
			job:      Job{Format: "flac", Source: f48, Normalize: true, TargetLUFS: -14, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: png, CoverMIME: "image/png"}},
			loudnorm: loudnormReport("-20.00", "-4.00"),
			fail:     "encode",
			loudness: loudness,
			encode:   "-nostdin -hide_banner -loglevel error -y -i IN -i COVER.png -map_metadata -1 -map 0:a -map 1:0 -c:v copy -disposition:v:0 attached_pic -metadata:s:v 'title=Album cover' -metadata:s:v 'comment=Cover (front)' -af volume=2.5dB -ar 48000 -c:a flac -sample_fmt s32 -bits_per_raw_sample:a 24 -frame_size:a 4096 -metadata title=Song -f flac OUT",
			err:      "ffmpeg: exit status 1: fake: first line\nfake failure",
		}, {
			name:    "the cover cannot be written",
			job:     Job{Format: "mp3", BitrateKbps: 320, Source: f48, Tags: &Tags{Metadata: []string{"title=Song"}, Cover: jpeg, CoverMIME: "image/jpeg"}},
			goneDir: true,
			errIs:   fs.ErrNotExist,
		}, {
			// The loudness pass comes before the cover is written.
			name:     "normalized, the cover cannot be written",
			job:      Job{Format: "mp3", BitrateKbps: 320, Source: f48, Normalize: true, TargetLUFS: -14, Tags: &Tags{Cover: jpeg}},
			goneDir:  true,
			loudnorm: loudnormReport("-20.00", "-10.00"),
			loudness: loudness,
			errIs:    fs.ErrNotExist,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			ff, runs := scripted(t, c.loudnorm, c.fail)
			dir := t.TempDir()
			j := c.job
			j.In, j.Out = filepath.Join(dir, "take.wav"), filepath.Join(dir, "Song.flac.part")
			if c.goneDir {
				j.In = filepath.Join(dir, "gone", "take.wav")
			}
			short, err := ff.Encode(context.Background(), j)
			switch {
			case c.err == "" && c.errIs == nil && err != nil:
				t.Fatalf("error %v", err)
			case c.err != "" && (err == nil || err.Error() != c.err):
				t.Errorf("error %v, want %q", err, c.err)
			case c.errIs != nil && !errors.Is(err, c.errIs):
				t.Errorf("error %v, want %v", err, c.errIs)
			}
			switch {
			case (short == nil) != (c.short == nil):
				t.Errorf("shortfall %+v, want %+v", short, c.short)
			case short != nil && *short != *c.short:
				t.Errorf("shortfall %+v, want %+v", *short, *c.short)
			}

			var got []string
			for _, r := range runs() {
				args := runArgs(t, r)
				names := map[string]string{j.In: "IN", j.Out: "OUT"}
				if in := inputsOf(args); len(in) > 1 {
					cover := in[1]
					base := filepath.Base(cover)
					if filepath.Dir(cover) != filepath.Dir(j.In) || !strings.HasPrefix(base, ".cover-") {
						t.Errorf("cover %s, want a .cover- file beside the input", cover)
					}
					names[cover] = "COVER" + filepath.Ext(base)
					if j.Tags == nil || !bytes.Equal(r.Cover, j.Tags.Cover) {
						t.Errorf("ffmpeg read a cover of %q", r.Cover)
					}
				}
				got = append(got, cmdline(args, names))
			}
			var want []string
			for _, run := range []string{c.loudness, c.encode} {
				if run != "" {
					want = append(want, run)
				}
			}
			if strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Errorf("ffmpeg ran\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			left, _ := filepath.Glob(filepath.Join(filepath.Dir(j.In), ".cover-*"))
			if len(left) > 0 {
				t.Errorf("covers left behind: %q", left)
			}
		})
	}
}

// Characterization: the presets of encode.format.
func TestPresetFor(t *testing.T) {
	for _, c := range []struct {
		format string
		want   Preset
		ok     bool
	}{
		{"mp3", Preset{Format: "mp3", Extension: "mp3", Muxer: "mp3", Encoder: "libmp3lame", Lossy: true}, true},
		{"aac", Preset{Format: "aac", Extension: "m4a", Muxer: "ipod", Encoder: "aac", Lossy: true}, true},
		{"flac", Preset{Format: "flac", Extension: "flac", Muxer: "flac", Encoder: "flac"}, true},
		{"wav", Preset{Format: "wav", Extension: "wav", Muxer: "wav"}, true},
		{"ogg", Preset{}, false},
		{"MP3", Preset{}, false},
		{"", Preset{}, false},
	} {
		if got, ok := PresetFor(c.format); got != c.want || ok != c.ok {
			t.Errorf("PresetFor(%q) = %+v, %v; want %+v, %v", c.format, got, ok, c.want, c.ok)
		}
	}
	if len(presets) != 4 {
		t.Errorf("%d presets, want 4", len(presets))
	}
}

// Characterization: the trim filter of TrimStart and TrimEnd.
func TestTrimFilter(t *testing.T) {
	for _, c := range []struct {
		start, end int64
		want       string
	}{
		{0, 0, ""},
		{-5, 0, ""},
		{0, -1, ""},
		{-5, -1, ""},
		{441, 0, "atrim=start_sample=441,asetpts=PTS-STARTPTS"},
		{441, -1, "atrim=start_sample=441,asetpts=PTS-STARTPTS"},
		{0, 40000, "atrim=start_sample=0:end_sample=40000,asetpts=PTS-STARTPTS"},
		{441, 40000, "atrim=start_sample=441:end_sample=40000,asetpts=PTS-STARTPTS"},
		// today: a negative start is passed on, and an end before the
		// start too; the finisher gives neither.
		{-5, 100, "atrim=start_sample=-5:end_sample=100,asetpts=PTS-STARTPTS"},
		{100, 50, "atrim=start_sample=100:end_sample=50,asetpts=PTS-STARTPTS"},
	} {
		if got := (Job{TrimStart: c.start, TrimEnd: c.end}).trimFilter(); got != c.want {
			t.Errorf("trim [%d, %d): %q, want %q", c.start, c.end, got, c.want)
		}
	}
}

// Characterization: the rate a file is written at, for a source's.
func TestFileRate(t *testing.T) {
	for _, c := range []struct{ rate, want int }{
		{0, 0},
		{8000, 8000},
		{22050, 22050},
		{44100, 44100},
		{48000, 48000},
		// A rate 44.1 kHz divides goes to 44.1 kHz.
		{88200, 44100},
		{132300, 44100},
		{176400, 44100},
		{352800, 44100},
		// Any other above 48 kHz goes to 48 kHz, whether 48 kHz divides
		// it or not.
		{48001, 48000},
		{64000, 48000},
		{96000, 48000},
		{192000, 48000},
		{384000, 48000},
	} {
		if got := FileRate(c.rate); got != c.want {
			t.Errorf("FileRate(%d) = %d, want %d", c.rate, got, c.want)
		}
	}
}

// Characterization: the resampling filter.
func TestResample(t *testing.T) {
	for rate, want := range map[int]string{
		44100: "aresample=44100:filter_size=256:phase_shift=20:cutoff=0.99",
		48000: "aresample=48000:filter_size=256:phase_shift=20:cutoff=0.99",
	} {
		if got := resample(rate); got != want {
			t.Errorf("resample(%d) = %q, want %q", rate, got, want)
		}
	}
}

// Characterization: a job's report for a phase is its Progress, told that
// phase, and nil without a Progress.
func TestJobReport(t *testing.T) {
	if r := (Job{}).report(proto.PhaseEncode); r != nil {
		t.Error("a job with no Progress reports")
	}
	var got []Progress
	j := Job{Progress: func(p Progress) { got = append(got, p) }}
	j.report(proto.PhaseLoudness)(Progress{Phase: proto.PhaseEncode, Done: time.Second, Idle: 2 * time.Second})
	j.report(proto.PhaseEncode)(Progress{})
	want := []Progress{{Phase: proto.PhaseLoudness, Done: time.Second, Idle: 2 * time.Second}, {Phase: proto.PhaseEncode}}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Errorf("reported %+v, want %+v", got, want)
	}
}
