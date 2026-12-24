package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// request is what the recorder got: one call's method and params.
type request struct {
	Method string          `json:"method"`
	Params json.RawMessage `json:"params"`
}

// answerOnce takes one call on a socket and answers it with an empty
// result; it returns the socket's path and the call it got.
func answerOnce(t *testing.T) (string, <-chan request) {
	t.Helper()
	// macOS caps socket paths at 104 bytes, shorter than t.TempDir().
	dir, err := os.MkdirTemp("", "spy")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	got := make(chan request, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		line, err := bufio.NewReader(conn).ReadBytes('\n')
		if err != nil {
			return
		}
		var r struct {
			request
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(line, &r) != nil {
			return
		}
		got <- r.request
		conn.Write([]byte(`{"jsonrpc":"2.0","id":` + string(r.ID) + `,"result":{}}` + "\n"))
	}()
	return path, got
}

// stop-encode stops a take on its way to its file, and shutdown waits for
// those takes unless told --stop-encodes.
func TestTheCLIStopsAnEncode(t *testing.T) {
	for _, c := range []struct {
		args   []string
		method string
		params string
	}{
		{[]string{"stop-encode", "s-001"}, "track.stop_encode", `{"id":"s-001"}`},
		{[]string{"shutdown"}, "core.shutdown", `{}`},
		{[]string{"shutdown", "--stop-encodes"}, "core.shutdown", `{"stop_encodes":true}`},
	} {
		path, got := answerOnce(t)
		root := newRoot(&bytes.Buffer{})
		root.SetArgs(append([]string{"--socket", path}, c.args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		r := <-got
		if r.Method != c.method || string(r.Params) != c.params {
			t.Errorf("%v sent %s %s, want %s %s", c.args, r.Method, r.Params, c.method, c.params)
		}
	}
}

// keep saves a take cut short after all, with track.keep: the one named,
// or with no id the one there is (#547).
func TestTheCLIKeepsATake(t *testing.T) {
	for _, c := range []struct {
		args   []string
		params string
	}{
		{[]string{"keep", "s-002"}, `{"id":"s-002"}`},
		{[]string{"keep"}, `{}`},
	} {
		path, got := answerOnce(t)
		var out bytes.Buffer
		root := newRoot(&out)
		root.SetArgs(append([]string{"--socket", path}, c.args...))
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", c.args, err)
		}
		select {
		case r := <-got:
			if r.Method != "track.keep" || string(r.Params) != c.params {
				t.Errorf("%v sent %s %s, want track.keep %s", c.args, r.Method, r.Params, c.params)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%v sent nothing to the recorder", c.args)
		}
		if got, want := out.String(), "saving the part that played\n"; got != want {
			t.Errorf("%v said %q, want %q", c.args, got, want)
		}
	}
}
