package meta

import (
	"bufio"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/godbus/dbus/v5"
)

// fakeBus is a session bus with the player on it, inside the test: it
// answers the calls MPRIS makes, over a pipe, and sends the signals a test
// gives. It starts no process.
type fakeBus struct {
	mu sync.Mutex
	// names are the bus names there are, and their owners.
	names map[string]string
	// props are the player's properties; nil, GetAll fails.
	props map[string]dbus.Variant
	// fail names the calls that fail, by member ("GetAll", "Get CanPlay",
	// "Set Volume", "Play", "AddMatch", "ListNames", "GetNameOwner <name>"),
	// with the D-Bus error each one answers.
	fail map[string]string
	// calls lists the player's methods called and the properties set,
	// with their arguments.
	calls []string
	// matches lists the match rules added.
	matches []string

	// w is the connection the bus answers and signals on: a bus serves
	// one at a time.
	wmu sync.Mutex
	w   io.Writer
}

func newFakeBus() *fakeBus {
	return &fakeBus{names: map[string]string{}, fail: map[string]string{}}
}

// connect gives a connection to the bus, ready to use, closed with the test.
func (b *fakeBus) connect(t *testing.T) *dbus.Conn {
	t.Helper()
	client, server := net.Pipe()
	go b.serve(server)
	conn, err := dbus.NewConn(client)
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Auth([]dbus.Auth{dbus.AuthAnonymous()}); err != nil {
		t.Fatal(err)
	}
	if err := conn.Hello(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	return conn
}

// serve answers one connection: the authentication, then the calls.
func (b *fakeBus) serve(rw io.ReadWriteCloser) {
	defer rw.Close()
	b.wmu.Lock()
	b.w = rw
	b.wmu.Unlock()
	r := bufio.NewReader(rw)
	if _, err := r.ReadByte(); err != nil {
		return
	}
	for begun := false; !begun; {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		f := strings.Fields(line)
		switch {
		case len(f) == 0:
			b.line("ERROR")
		case f[0] == "AUTH" && len(f) == 1:
			b.line("REJECTED EXTERNAL DBUS_COOKIE_SHA1 ANONYMOUS")
		case f[0] == "AUTH" && f[1] == "DBUS_COOKIE_SHA1":
			// The cookie's context, its id, and the bus's challenge.
			b.line("DATA " + hex.EncodeToString([]byte("org_freedesktop_general 1 bus-challenge")))
		case f[0] == "AUTH", f[0] == "DATA":
			b.line("OK 0123456789abcdef0123456789abcdef")
		case f[0] == "BEGIN":
			begun = true
		default:
			b.line("ERROR")
		}
	}
	for {
		msg, err := dbus.DecodeMessage(r)
		if err != nil {
			return
		}
		if msg.Type == dbus.TypeMethodCall {
			b.answer(msg)
		}
	}
}

func (b *fakeBus) line(s string) {
	b.wmu.Lock()
	defer b.wmu.Unlock()
	io.WriteString(b.w, s+"\r\n")
}

func (b *fakeBus) send(m *dbus.Message) {
	if len(m.Body) > 0 {
		m.Headers[dbus.FieldSignature] = dbus.MakeVariant(dbus.SignatureOf(m.Body...))
	}
	b.wmu.Lock()
	defer b.wmu.Unlock()
	if err := m.EncodeTo(b.w, binary.LittleEndian); err != nil {
		panic(err)
	}
}

func header(m *dbus.Message, f dbus.HeaderField) string {
	v, ok := m.Headers[f]
	if !ok {
		return ""
	}
	switch s := v.Value().(type) {
	case string:
		return s
	case dbus.ObjectPath:
		return string(s)
	}
	return ""
}

func (b *fakeBus) answer(call *dbus.Message) {
	member := header(call, dbus.FieldMember)
	key := member
	switch member {
	case "Get", "Set":
		key += " " + call.Body[1].(string)
	case "GetNameOwner":
		key += " " + call.Body[0].(string)
	}
	b.mu.Lock()
	failure, fails := b.fail[key]
	var body []any
	switch member {
	case "Hello":
		body = []any{":1.1"}
	case "ListNames":
		names := []string{"org.freedesktop.DBus"}
		for n := range b.names {
			names = append(names, n)
		}
		body = []any{names}
	case "GetNameOwner":
		owner, ok := b.names[call.Body[0].(string)]
		if !ok && !fails {
			failure, fails = "org.freedesktop.DBus.Error.NameHasNoOwner", true
		}
		body = []any{owner}
	case "GetAll":
		if b.props == nil && !fails {
			failure, fails = "org.freedesktop.DBus.Error.UnknownMethod", true
		}
		body = []any{b.props}
	case "Get":
		v, ok := b.props[call.Body[1].(string)]
		if !ok && !fails {
			failure, fails = "org.freedesktop.DBus.Error.InvalidArgs", true
		}
		body = []any{v}
	case "Set":
		b.calls = append(b.calls, fmt.Sprintf("Set %s %v", call.Body[1], call.Body[2].(dbus.Variant).Value()))
	case "AddMatch":
		b.matches = append(b.matches, call.Body[0].(string))
	case "RemoveMatch":
	default:
		var args []string
		for _, a := range call.Body {
			args = append(args, fmt.Sprint(a))
		}
		b.calls = append(b.calls, strings.TrimSpace(member+" "+strings.Join(args, " ")))
	}
	b.mu.Unlock()
	reply := &dbus.Message{Type: dbus.TypeMethodReply, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldReplySerial: dbus.MakeVariant(call.Serial()),
	}, Body: body}
	if fails {
		reply.Type = dbus.TypeError
		reply.Headers[dbus.FieldErrorName] = dbus.MakeVariant(failure)
		reply.Body = []any{"the fake bus fails " + key}
	}
	b.send(reply)
}

// signal sends a signal from sender.
func (b *fakeBus) signal(sender string, path dbus.ObjectPath, name string, body ...any) {
	i := strings.LastIndex(name, ".")
	b.send(&dbus.Message{Type: dbus.TypeSignal, Headers: map[dbus.HeaderField]dbus.Variant{
		dbus.FieldSender:    dbus.MakeVariant(sender),
		dbus.FieldPath:      dbus.MakeVariant(path),
		dbus.FieldInterface: dbus.MakeVariant(name[:i]),
		dbus.FieldMember:    dbus.MakeVariant(name[i+1:]),
	}, Body: body})
}

func (b *fakeBus) called() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.calls...)
}

func (b *fakeBus) matched() []string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return append([]string(nil), b.matches...)
}

// listen serves the bus on a TCP port of this computer, as a session bus
// address names it, until the test ends.
func (b *fakeBus) listen(t *testing.T) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go b.serve(c)
		}
	}()
	return fmt.Sprintf("tcp:host=127.0.0.1,port=%d", l.Addr().(*net.TCPAddr).Port)
}
