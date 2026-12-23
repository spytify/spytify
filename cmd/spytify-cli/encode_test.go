package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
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
