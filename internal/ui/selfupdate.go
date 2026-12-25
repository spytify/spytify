package ui

import (
	"context"
	"errors"
	"fmt"
	"time"

	"fyne.io/fyne/v2"

	"github.com/spytify/spytify/internal/ui/lang"
	"github.com/spytify/spytify/internal/ui/model"
	"github.com/spytify/spytify/internal/update"
	"github.com/spytify/spytify/pkg/proto"
)

// updateLaterKey keeps the release the user said Later to: it is not asked
// about again, and its button stays in the bar.
const updateLaterKey = "update-later"

type release struct{ tag, page string }

// The update itself; tests replace both.
var (
	updatePossible = update.Possible
	updateRun      = update.Run
)

// busy says whether a session runs or its takes are on their way to their
// files: an update would lose them.
func busy(s model.State) bool { return s.Recording() || len(encodingRows(s)) > 0 }

func (a *App) showUpdate(text string) {
	a.update.SetText(text)
	a.update.OnTapped = a.askUpdate
	a.update.Show()
	a.bar.Refresh()
}

// offerUpdate asks about a newer release once, as soon as nothing records
// and no other question is on the window.
func (a *App) offerUpdate() {
	if a.offer.tag == "" || a.offerAsked || a.last.Conn != model.Connected || busy(a.last) || a.win.Canvas().Overlays().Top() != nil {
		return
	}
	a.offerAsked = true
	a.askUpdate()
}

func (a *App) askUpdate() {
	if a.updating {
		return
	}
	r := a.offer
	if busy(a.last) {
		a.showError(errors.New(lang.UpdateBusy))
		return
	}
	self := updatePossible()
	text, yes := lang.UpdateByHand, lang.UpdateDownload
	if self {
		text, yes = lang.UpdateSelf, lang.UpdateNow
	}
	showText(a.win, fmt.Sprintf(lang.UpdateTitle, r.tag), fmt.Sprintf(text, proto.Version), lang.UpdateLater, yes, func(ok bool) {
		switch {
		case !ok:
			a.fa.Preferences().SetString(updateLaterKey, r.tag)
		case self:
			a.startUpdate(r)
		default:
			a.openURL(r.page)
		}
	})
}

func (a *App) startUpdate(r release) {
	a.noteAction("update")
	a.updating = true
	a.showUpdate(lang.Updating)
	a.calls.Go(func() {
		closed := false
		err := updateRun(context.Background(), r.tag, a.opts.StateDir, func() error {
			err := a.closeRecorder()
			closed = err == nil
			return err
		})
		fyne.Do(func() {
			if err == nil {
				// The new version opens once this one is closed.
				a.quitApp()
				return
			}
			a.updating = false
			a.showUpdate(fmt.Sprintf(lang.UpdateTo, r.tag))
			if !errors.Is(err, update.ErrCancelled) {
				a.showError(err)
			}
			if closed {
				a.StartDaemon()
			}
		})
	})
}

// closeRecorder ends the recorder for the update, unless it has something to
// record or save.
func (a *App) closeRecorder() error {
	if busy(a.m.Snapshot()) {
		return errors.New(lang.UpdateBusy)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if a.m.Snapshot().Conn != model.Connected {
		return nil
	}
	if err := a.link.Do(ctx, proto.MethodCoreShutdown, proto.CoreShutdownParams{}, nil); err != nil {
		return err
	}
	for end := time.Now().Add(recorderCloses); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if a.m.Snapshot().Conn != model.Connected {
			return nil
		}
	}
	return errors.New(lang.UpdateRecorder)
}

// recorderCloses is how long the recorder has to close.
const recorderCloses = 15 * time.Second
