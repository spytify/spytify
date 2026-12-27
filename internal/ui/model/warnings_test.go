package model

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/pkg/proto"
)

// The warnings read as testdata/warnings.golden pins them on each system:
// for the recorder's, the words it wrote itself before the lexicon had them.
func TestPinnedWarnings(t *testing.T) {
	call := &proto.AudioSource{SampleRate: 16000, Channels: 1}
	f8 := &proto.AudioSource{SampleRate: 8000, Channels: 2}
	var b strings.Builder
	for _, goos := range []string{"darwin", "windows", "linux"} {
		fmt.Fprintf(&b, "%s stall: %s\n", goos, WarningText(proto.ErrorEvent{Code: proto.ErrorCaptureStalled}, goos))
		fmt.Fprintf(&b, "%s silent: %s\n", goos, WarningText(proto.ErrorEvent{Code: proto.ErrorCaptureSilent}, goos))
		fmt.Fprintf(&b, "%s call: %s\n", goos, WarningText(proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Source: call}, goos))
		fmt.Fprintf(&b, "%s 8 kHz: %s\n", goos, WarningText(proto.ErrorEvent{Code: proto.ErrorCaptureLowQuality, Source: f8}, goos))
	}
	free := int64(80)
	fmt.Fprintf(&b, "disk full: %s\n", WarningText(proto.ErrorEvent{Code: proto.ErrorDiskFull, FreeMB: &free}, "linux"))
	for _, pct := range []int{40, 0} {
		fmt.Fprintf(&b, "volume %d%%: %s\n", pct, WarningText(proto.ErrorEvent{Code: proto.ErrorPlayerVolumeLow, Volume: &pct}, "darwin"))
	}
	golden, err := os.ReadFile("testdata/warnings.golden")
	if err != nil {
		t.Fatal(err)
	}
	// Git may check text out with CRLF on Windows.
	want := strings.ReplaceAll(string(golden), "\r\n", "\n")
	if got := b.String(); got != want {
		t.Errorf("warnings:\n%s\nwant, from testdata/warnings.golden:\n%s", got, want)
	}
}

// A system with no advice of its own gets Linux's.
func TestOtherSystemsGetLinuxsAdvice(t *testing.T) {
	stalled := proto.ErrorEvent{Code: proto.ErrorCaptureStalled}
	if got, want := WarningText(stalled, "freebsd"), WarningText(stalled, "linux"); got != want {
		t.Errorf("freebsd: %q, want %q", got, want)
	}
}

// A code the lexicon does not word, and a warning without the facts its
// words need, as an older recorder sends, keep the recorder's message.
func TestWarningsTheLexiconCannotWordKeepTheRecordersMessage(t *testing.T) {
	for _, e := range []proto.ErrorEvent{
		{Code: proto.ErrorRingOverflow, Msg: "12 frames lost"},
		{Code: proto.ErrorCaptureLowQuality, Msg: "The player's output device runs at 16 kHz mono, not fit for recording"},
		{Code: proto.ErrorDiskFull, Msg: "only 10 MB free in the output folder"},
		{Code: proto.ErrorPlayerVolumeLow, Msg: "the player's volume is at 40%: tracks recorded now are quieter"},
	} {
		if got := WarningText(e, "darwin"); got != e.Msg {
			t.Errorf("%s: %q, want the recorder's %q", e.Code, got, e.Msg)
		}
	}
}

// A failed player heard check says what the only silence warning says;
// passed, and like every other check, it keeps the recorder's detail.
func TestAFailedPlayerHeardCheckSaysTheSilenceWarning(t *testing.T) {
	for _, goos := range []string{"darwin", "windows", "linux"} {
		failed := proto.Check{ID: proto.CheckPlayerHeard, Name: "player heard", Detail: "only silence from the player"}
		if got, want := CheckDetail(failed, goos), WarningText(proto.ErrorEvent{Code: proto.ErrorCaptureSilent}, goos); got != want {
			t.Errorf("%s: %q, want %q", goos, got, want)
		}
	}
	for _, c := range []proto.Check{
		{ID: proto.CheckPlayerHeard, Name: "player heard", OK: true, Detail: "no silence heard"},
		{Name: "ffmpeg found", Detail: "not on PATH"},
	} {
		if got := CheckDetail(c, "darwin"); got != c.Detail {
			t.Errorf("%+v: %q, want the recorder's", c, got)
		}
	}
}

// The silence warning says first, on every system, to check that the
// player plays on this computer, as it may carry on on the account's phone
// (#802); then its own volume; then the system's: its mixer, or on macOS
// the System Audio Recording permission.
func TestTheSilenceWarningSaysThisComputerThenThePlayersVolume(t *testing.T) {
	for goos, then := range map[string]string{
		"darwin":  "Screen & System Audio Recording",
		"windows": "Volume mixer",
		"linux":   "sound settings",
	} {
		w := WarningText(proto.ErrorEvent{Code: proto.ErrorCaptureSilent}, goos)
		here := strings.Index(w, "Check that the player plays on this computer, not on another device such as your phone or a TV,")
		volume := strings.Index(w, "not muted in its own volume")
		if here < 0 || volume < here || !strings.Contains(w[volume:], then) {
			t.Errorf("%s: %q, want this computer, then the player's own volume, then %q", goos, w, then)
		}
	}
}

// A write to the output folder that Windows refused, access denied, says
// after the recorder's reason that ransomware protection may hold the
// folder and how to let Spytify write there; in the check's detail and in
// the session's warnings alike (#887). On macOS and Linux it says the
// system refused and what to do. A write that failed for another reason
// keeps its reason alone.
func TestADeniedOutputFolderNamesRansomwareProtectionOnWindows(t *testing.T) {
	const reason = `mkdir C:\Users\u\Music\Spytify: Access is denied.`
	check := proto.Check{ID: proto.CheckOutputWritable, Name: "output folder writable", Detail: reason, Args: []string{"denied"}}
	events := []proto.ErrorEvent{
		{Code: proto.ErrorOutputDir, Msg: reason, Fatal: true, Denied: true},
		{Code: proto.ErrorTempFile, Msg: `open C:\Users\u\Music\Spytify\.spytify\s-1.wav: Access is denied.`, Denied: true},
		{Code: proto.ErrorRename, Msg: "Midnight Ferry: rename: Access is denied.", Denied: true},
	}
	want := reason + " " + lang.OutputDeniedWindows
	if got := CheckDetail(check, "windows"); got != want {
		t.Errorf("check on windows: %q, want %q", got, want)
	}
	for _, e := range events {
		if got := WarningText(e, "windows"); got != e.Msg+" "+lang.OutputDeniedWindows {
			t.Errorf("%s on windows: %q, want the reason then the ransomware protection", e.Code, got)
		}
	}
	for _, goos := range []string{"darwin", "linux"} {
		if got := CheckDetail(check, goos); got != reason+" "+lang.OutputDenied {
			t.Errorf("check on %s: %q, want the reason then the generic advice", goos, got)
		}
		for _, e := range events {
			if got := WarningText(e, goos); got != e.Msg+" "+lang.OutputDenied {
				t.Errorf("%s on %s: %q, want the reason then the generic advice", e.Code, goos, got)
			}
		}
	}
	// A reason with no period, as Go words "permission denied" on macOS
	// and Linux, gets one before the advice.
	unix := check
	unix.Detail = "mkdir /Users/u/Music/Spytify: permission denied"
	if got := CheckDetail(unix, "darwin"); got != unix.Detail+". "+lang.OutputDenied {
		t.Errorf("check on darwin: %q, want a period before the advice", got)
	}
	notDenied := check
	notDenied.Args = nil
	notDenied.Detail = `mkdir E:\Spytify: The system cannot find the path specified.`
	for _, goos := range []string{"windows", "darwin", "linux"} {
		if got := CheckDetail(notDenied, goos); got != notDenied.Detail {
			t.Errorf("unreachable folder on %s: %q, want the reason alone", goos, got)
		}
	}
	if !strings.Contains(lang.OutputDeniedWindows, "spytifyd.exe") || !strings.Contains(lang.OutputDeniedWindows, "ffmpeg.exe") {
		t.Errorf("%q does not name both programs that write there", lang.OutputDeniedWindows)
	}
}

// A capture helper missing next to the recorder says, in the user's words,
// to extract the download again and that an antivirus may have removed it,
// not how a developer builds it (#934). Another failure keeps the
// recorder's reason.
func TestAMissingCaptureHelperSaysToExtractAgain(t *testing.T) {
	missing := proto.Check{ID: proto.CheckHelper, Name: "capture helper", Detail: "spytify-tap.exe not found next to spytifyd or on PATH; build it with scripts/build-windows.sh, or set SPYTIFY_TAP", Args: []string{"missing"}}
	want := "spytify-tap.exe, the capture helper, is not next to Spytify. Extract the whole download again and start Spytify from there; if it is still missing, an antivirus may have removed it."
	if got := CheckDetail(missing, "windows"); got != want {
		t.Errorf("missing helper: %q, want %q", got, want)
	}
	other := proto.Check{ID: proto.CheckHelper, Name: "capture helper", Detail: `SPYTIFY_TAP: CreateFile C:\tap.exe: Access is denied.`}
	if got := CheckDetail(other, "windows"); got != other.Detail {
		t.Errorf("other failure: %q, want the reason alone", got)
	}
	found := proto.Check{ID: proto.CheckHelper, Name: "capture helper", OK: true, Detail: `C:\Spytify\spytify-tap.exe`, Args: []string{`C:\Spytify\spytify-tap.exe`}}
	if got := CheckDetail(found, "windows"); got != found.Detail {
		t.Errorf("found helper: %q, want its path", got)
	}
}

// A player whose media session Windows lists with no app id does publish
// one, so the warning and the media sessions check say that, and name no
// setting of the player's, whichever player it is (#965).
func TestASessionWithNoAppIDNamesNoSetting(t *testing.T) {
	for _, def := range []bool{true, false} {
		whose := "other_player"
		if def {
			whose = proto.DefaultPlayer
		}
		warning := WarningText(proto.ErrorEvent{Code: proto.ErrorNoMediaSession, DefaultPlayer: def, NoAppID: true}, "windows")
		check := CheckDetail(proto.Check{ID: proto.CheckMediaSessions, Args: []string{proto.NoAppID, whose, ""}}, "windows")
		for what, got := range map[string]string{"warning": warning, "check": check} {
			if got != lang.NoMediaSessionNoAppID || strings.Contains(got, "overlay") || strings.Contains(got, "settings") {
				t.Errorf("default player %v, %s: %q, want %q", def, what, got, lang.NoMediaSessionNoAppID)
			}
		}
	}
}
