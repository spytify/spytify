package awake

import (
	"bufio"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

// bus starts a private D-Bus daemon that stands for both the session's and
// the system's.
func bus(t *testing.T) *dbus.Conn {
	t.Helper()
	path, err := exec.LookPath("dbus-daemon")
	if err != nil {
		t.Skip("no dbus-daemon")
	}
	cmd := exec.Command(path, "--session", "--nofork", "--print-address")
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cmd.Process.Kill(); cmd.Wait() })
	addr, err := bufio.NewReader(out).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	addr = strings.TrimSpace(addr)
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", addr)
	t.Setenv("DBUS_SYSTEM_BUS_ADDRESS", addr)
	conn, err := dbus.Connect(addr)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

func serve(t *testing.T, conn *dbus.Conn, v any, path dbus.ObjectPath, iface, name string) {
	t.Helper()
	if err := conn.Export(v, path, iface); err != nil {
		t.Fatal(err)
	}
	if r, err := conn.RequestName(name, dbus.NameFlagDoNotQueue); err != nil || r != dbus.RequestNameReplyPrimaryOwner {
		t.Fatalf("name %s: %v %v", name, r, err)
	}
}

// asked is what a service was asked, handed from the bus's goroutine to the
// test's.
type asked struct {
	from       dbus.Sender
	flags      uint32
	what, mode string
}

type gnome chan asked

func (g gnome) Inhibit(from dbus.Sender, _ string, _ uint32, _ string, flags uint32) (uint32, *dbus.Error) {
	g <- asked{from: from, flags: flags}
	return 1, nil
}

type desktop chan asked

func (d desktop) Inhibit(from dbus.Sender, _, _ string) (uint32, *dbus.Error) {
	d <- asked{from: from}
	return 1, nil
}

type logind struct {
	asked chan asked
	fd    dbus.UnixFD
}

func (l logind) Inhibit(what, _, _, mode string) (dbus.UnixFD, *dbus.Error) {
	l.asked <- asked{what: what, mode: mode}
	return l.fd, nil
}

func onBus(t *testing.T, conn *dbus.Conn, name dbus.Sender) bool {
	t.Helper()
	var has bool
	if err := conn.BusObject().Call("org.freedesktop.DBus.NameHasOwner", 0, string(name)).Store(&has); err != nil {
		t.Fatal(err)
	}
	return has
}

// gone waits for a caller to leave the bus, which ends what it asked for.
func gone(t *testing.T, conn *dbus.Conn, name dbus.Sender) bool {
	t.Helper()
	for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if !onBus(t, conn, name) {
			return true
		}
	}
	return false
}

func TestGnomeHoldsUntilRelease(t *testing.T) {
	conn := bus(t)
	g := make(gnome, 1)
	serve(t, conn, g, "/org/gnome/SessionManager", "org.gnome.SessionManager", "org.gnome.SessionManager")
	release, err := Hold()
	if err != nil {
		t.Fatal(err)
	}
	a := <-g
	if a.flags != 4 {
		t.Errorf("flags %d, want 4: suspend only, so the screen may turn off", a.flags)
	}
	if !onBus(t, conn, a.from) {
		t.Error("the hold ended before release")
	}
	release()
	release()
	if !gone(t, conn, a.from) {
		t.Error("the hold outlived release")
	}
}

func TestOtherDesktopsHoldUntilRelease(t *testing.T) {
	conn := bus(t)
	d := make(desktop, 1)
	serve(t, conn, d, "/org/freedesktop/PowerManagement/Inhibit", "org.freedesktop.PowerManagement.Inhibit", "org.freedesktop.PowerManagement")
	release, err := Hold()
	if err != nil {
		t.Fatal(err)
	}
	a := <-d
	if !onBus(t, conn, a.from) {
		t.Error("the hold ended before release")
	}
	release()
	if !gone(t, conn, a.from) {
		t.Error("the hold outlived release")
	}
}

func TestLogindHoldsUntilRelease(t *testing.T) {
	conn := bus(t)
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	l := logind{asked: make(chan asked, 1), fd: dbus.UnixFD(w.Fd())}
	serve(t, conn, l, "/org/freedesktop/login1", "org.freedesktop.login1.Manager", "org.freedesktop.login1")
	release, err := Hold()
	if err != nil {
		t.Fatal(err)
	}
	w.Close() // only the copy Hold got is left open
	if a := <-l.asked; a.what != "idle" || a.mode != "block" {
		t.Errorf("asked logind for %q %q, want idle block", a.what, a.mode)
	}
	closed := make(chan struct{})
	go func() { r.Read(make([]byte, 1)); close(closed) }()
	select {
	case <-closed:
		t.Fatal("the hold ended before release")
	case <-time.After(100 * time.Millisecond):
	}
	release()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Error("the hold outlived release")
	}
}

func TestNoServiceIsAnError(t *testing.T) {
	bus(t)
	if release, err := Hold(); err == nil {
		release()
		t.Error("a hold with no service to give it")
	}
}
