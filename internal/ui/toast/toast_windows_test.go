package toast

import (
	"errors"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/go-ole/go-ole"
)

// onScreen says whether the tests may show a toast: on CI, or with
// SPYTIFY_REAL_OPEN set. Elsewhere it would pop up on the desktop of
// whoever runs them.
func onScreen() bool {
	return os.Getenv("CI") != "" || os.Getenv("SPYTIFY_REAL_OPEN") != ""
}

// A title or a track name with XML's own characters stays text in the
// toast.
func TestTheToastEscapesItsText(t *testing.T) {
	got := toastXML(`Rock & Roll`, `<b>"Song"</b>`, `C:\Users\listener\icon.png`)
	for _, want := range []string{
		`<text id="1">Rock &amp; Roll</text>`,
		`<text id="2">&lt;b&gt;&#34;Song&#34;&lt;/b&gt;</text>`,
		`src="file:///C:\Users\listener\icon.png"`,
	} {
		if !strings.Contains(got, want) {
			t.Errorf("%s lacks %s", got, want)
		}
	}
	if got := toastXML("a", "b", ""); !strings.Contains(got, `template="ToastText02"`) || strings.Contains(got, "<image") {
		t.Errorf("without an icon: %s", got)
	}
}

// The Windows Runtime makes the toast in this process: LoadXml reads the
// XML (and refuses a broken one), and the factory makes a toast of it. On
// CI, or with SPYTIFY_REAL_OPEN set, the notifier also takes it. Showing it
// needs a desktop session, which CI may not have: its answer is logged, not
// checked.
func TestAToastIsMadeInProcess(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := ole.RoInitialize(1); err != nil {
		var oe *ole.OleError
		if !errors.As(err, &oe) || oe.Code() != 1 {
			t.Fatal(err)
		}
	}
	if _, err := newToast("<toast><visual>"); err == nil || !strings.Contains(err.Error(), "LoadXml") {
		t.Errorf("a broken toast: %v", err)
	}
	toast, err := newToast(toastXML("Track saved", "Song · Artist", ""))
	if err != nil {
		t.Fatal(err)
	}
	defer toast.Release()
	if !onScreen() {
		t.Log("not shown: set SPYTIFY_REAL_OPEN=1 to show it")
		return
	}
	t.Logf("shown: %v", pushToast("org.spytify.ui.test", toast))
}

// Show starts its thread in the Windows Runtime and makes the toast there;
// only Windows' answer to showing it may be an error. Off CI, without
// SPYTIFY_REAL_OPEN, the toast is handed to a stand-in for Windows.
func TestShowMakesTheToastOnItsThread(t *testing.T) {
	var pushed []string
	if !onScreen() {
		saved := push
		push = func(appID string, toast *ole.IUnknown) error {
			if toast == nil {
				return errors.New("no toast")
			}
			pushed = append(pushed, appID)
			return nil
		}
		t.Cleanup(func() { push = saved })
	}
	err := Show("org.spytify.ui.test", "Track saved", "Song · Artist", "")
	if err != nil && !strings.HasPrefix(err.Error(), "IToastNotifier.Show") && !strings.HasPrefix(err.Error(), "IToastNotificationManagerStatics") {
		t.Fatal(err)
	}
	if !onScreen() {
		if err != nil || !slices.Equal(pushed, []string{"org.spytify.ui.test"}) {
			t.Errorf("handed %q to Windows, %v; want the toast under org.spytify.ui.test", pushed, err)
		}
		return
	}
	t.Logf("shown: %v", err)
}
