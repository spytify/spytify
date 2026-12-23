package core

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"syscall"

	"github.com/spytify/spytify/internal/place"
)

// outputFacts say where the output folder is, never its path, so the bug
// tracker can tell an unplugged drive from a cloud folder or one the
// system protects. err is what outputWritable returned.
func outputFacts(dir string, err error, isDefault bool) map[string]string {
	facts := map[string]string{"output.default": yesNo(isDefault)}
	fi, statErr := os.Stat(dir)
	facts["output.exists"] = yesNo(statErr == nil && fi.IsDir())
	var perr *os.PathError
	if errors.As(err, &perr) {
		facts["output.op"] = perr.Op
	}
	var errno syscall.Errno
	if errors.As(err, &errno) {
		facts["output.errno"] = strconv.FormatUint(uint64(errno), 10)
	}
	placeFacts(dir, facts)
	return facts
}

// placeFacts adds where dir is (place.Facts) under "output.", and where
// the Music folder is, which the former default output folder was in.
func placeFacts(dir string, facts map[string]string) {
	place.Facts(dir, "output.", facts)
	if where, cloud := place.Music(); where != "" {
		facts["output.music"], facts["output.music_cloud"] = where, cloud
	}
}

// formatFacts writes facts as the log does: key=value, sorted.
func formatFacts(facts map[string]string) string {
	keys := make([]string, 0, len(facts))
	for k := range facts {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte(' ')
		}
		v := facts[k]
		if v == "" || strings.ContainsAny(v, " \"=") {
			v = strconv.Quote(v)
		}
		fmt.Fprintf(&b, "%s=%s", k, v)
	}
	return b.String()
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
