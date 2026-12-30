package encode

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"

	"github.com/spytify/spytify/pkg/proto"
)

// loudness is a track's integrated loudness, in LUFS, and true peak, in
// dBTP.
type loudness struct {
	I, TP float64
}

// TruePeak is the true peak, in dBTP, that Normalize raises a track to at
// most.
const TruePeak = -1.5

// Shortfall is a track whose peaks kept Normalize from raising it to its
// target: its loudness as measured, the gain it got and the target.
type Shortfall struct {
	InputLUFS, GainDB, TargetLUFS float64
}

// Under is how far under its target the track ends, in LU.
func (s Shortfall) Under() float64 { return s.TargetLUFS - s.InputLUFS - s.GainDB }

// reachedLU is how far under its target, in LU, a track still counts as
// raised to it.
const reachedLU = 0.1

func (f *FFmpeg) measure(ctx context.Context, j Job, filters []string) (*loudness, error) {
	af := append(append([]string{}, filters...), "loudnorm=I="+num(j.TargetLUFS)+":TP="+num(TruePeak)+":LRA=11:print_format=json")
	out, err := f.run(ctx, "encode: loudness pass", []string{"-nostdin", "-hide_banner", "-i", j.In, "-af", strings.Join(af, ","), "-f", "null", "-"}, j.report(proto.PhaseLoudness))
	if err != nil {
		return nil, err
	}
	start := strings.LastIndex(out, "{")
	end := strings.LastIndex(out, "}")
	if start < 0 || end < start {
		return nil, fmt.Errorf("encode: no loudness report in ffmpeg output")
	}
	var report struct {
		I  string `json:"input_i"`
		TP string `json:"input_tp"`
	}
	if err := json.Unmarshal([]byte(out[start:end+1]), &report); err != nil {
		return nil, fmt.Errorf("encode: loudness report: %w", err)
	}
	i, err := strconv.ParseFloat(report.I, 64)
	if err != nil || math.IsInf(i, 0) || i < -70 {
		// Silence or near silence: nothing to normalise.
		return nil, nil
	}
	tp, err := strconv.ParseFloat(report.TP, 64)
	if err != nil {
		return nil, fmt.Errorf("encode: loudness report: true peak %q", report.TP)
	}
	return &loudness{I: i, TP: tp}, nil
}

// gain is the one gain, in dB, that Normalize applies to a track measured
// as ln. A track louder than target is lowered to it, which lowers its
// peaks too. A quieter one is raised to it as far as its true peak stays
// at TruePeak or under, and is never lowered for its peaks: a track whose
// peaks are loud for its loudness stays below the target.
func (ln loudness) gain(target float64) float64 {
	g := target - ln.I
	if g <= 0 {
		return g
	}
	return max(0, min(g, TruePeak-ln.TP))
}
