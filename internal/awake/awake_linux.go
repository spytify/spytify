package awake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/godbus/dbus/v5"
)

// askTimeout bounds each question: a desktop that hangs must not hold up a
// recording.
const askTimeout = 2 * time.Second

// gnomeInhibitSuspend is the GNOME session's flag for suspending. Its idle
// flag, 8, would keep the screen on too.
const gnomeInhibitSuspend = uint32(4)

// Hold keeps the computer awake until release is called. No one service
// covers every desktop, so it asks all three and keeps each that answers:
// GNOME's session, the freedesktop service that KDE and Xfce have, and
// logind, for its own idle action. It fails when none does.
func Hold() (release func(), err error) {
	var held []func()
	var errs []error
	if conn, err := dbus.ConnectSessionBus(); err != nil {
		errs = append(errs, fmt.Errorf("session bus: %w", err))
	} else {
		var cookie uint32
		gnome := ask(conn, "org.gnome.SessionManager", "/org/gnome/SessionManager",
			"org.gnome.SessionManager.Inhibit", &cookie, "org.spytify.Spytify", uint32(0), reason, gnomeInhibitSuspend)
		desktop := ask(conn, "org.freedesktop.PowerManagement", "/org/freedesktop/PowerManagement/Inhibit",
			"org.freedesktop.PowerManagement.Inhibit.Inhibit", &cookie, "Spytify", reason)
		if gnome != nil && desktop != nil {
			conn.Close()
			errs = append(errs, gnome, desktop)
		} else {
			// Both let go when the connection that asked closes.
			held = append(held, func() { conn.Close() })
		}
	}
	if conn, err := dbus.ConnectSystemBus(); err != nil {
		errs = append(errs, fmt.Errorf("system bus: %w", err))
	} else {
		var fd dbus.UnixFD
		err := ask(conn, "org.freedesktop.login1", "/org/freedesktop/login1",
			"org.freedesktop.login1.Manager.Inhibit", &fd, "idle", "Spytify", reason, "block")
		conn.Close()
		if err != nil {
			errs = append(errs, err)
		} else {
			// logind holds as long as the file is open.
			syscall.CloseOnExec(int(fd))
			held = append(held, func() { syscall.Close(int(fd)) })
		}
	}
	if len(held) == 0 {
		why := make([]string, len(errs))
		for i, err := range errs {
			why[i] = err.Error()
		}
		return nil, errors.New(strings.Join(why, "; "))
	}
	return sync.OnceFunc(func() {
		for _, f := range held {
			f()
		}
	}), nil
}

// ask calls a method of a service that already runs, and starts none.
func ask(conn *dbus.Conn, service string, path dbus.ObjectPath, method string, reply any, args ...any) error {
	ctx, cancel := context.WithTimeout(context.Background(), askTimeout)
	defer cancel()
	if err := conn.Object(service, path).CallWithContext(ctx, method, dbus.FlagNoAutoStart, args...).Store(reply); err != nil {
		return fmt.Errorf("%s: %w", service, err)
	}
	return nil
}
