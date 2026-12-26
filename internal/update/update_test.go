package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// release serves a release's files, signed with a key the app has.
func release(t *testing.T, tag string, files map[string][]byte) (sign func([]byte) []byte) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, ok := files[strings.TrimPrefix(r.URL.Path, "/"+tag+"/")]
		if !ok {
			http.NotFound(w, r)
			return
		}
		w.Write(b)
	}))
	oldKey, oldBase := Key, base
	Key, base = base64.StdEncoding.EncodeToString(der), srv.URL+"/"
	t.Cleanup(func() { srv.Close(); Key, base = oldKey, oldBase })
	return func(b []byte) []byte { return ed25519.Sign(priv, b) }
}

func sums(files map[string][]byte) []byte {
	var b bytes.Buffer
	for name, data := range files {
		h := sha256.Sum256(data)
		fmt.Fprintf(&b, "%s  %s\n", hex.EncodeToString(h[:]), name)
	}
	return b.Bytes()
}

func zipOf(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := zip.NewWriter(&b)
	for name, text := range files {
		w, err := z.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(text))
	}
	if err := z.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func read(path string) string { b, _ := os.ReadFile(path); return string(b) }

func TestOnlyFullVersionsAreOfficial(t *testing.T) {
	for tag, want := range map[string]bool{"2.1.0": true, "v2.1.0": true, "1.13": true, "2.1.0-alpha.1": false, "2.1.0/../x": false, "": false} {
		if Official(tag) != want {
			t.Errorf("Official(%q) = %v", tag, !want)
		}
	}
}

func TestTheStandaloneFolderIsUpdated(t *testing.T) {
	name := ZipName("2.1.0")
	top := strings.TrimSuffix(name, ".zip") + "/"
	files := map[string][]byte{name: zipOf(t, map[string]string{top + "Spytify.exe": "new app", top + "opengl/opengl32.dll": "new gl", top + "NEW.txt": "added"})}
	sign := release(t, "2.1.0", files)
	files["SHA256SUMS"] = sums(map[string][]byte{name: files[name]})
	files["SHA256SUMS.sig"] = sign(files["SHA256SUMS"])
	setup := func() string {
		dir := t.TempDir()
		write(t, filepath.Join(dir, "Spytify.exe"), "old app")
		write(t, filepath.Join(dir, "opengl", "opengl32.dll"), "old gl")
		write(t, filepath.Join(dir, "mine.txt"), "mine")
		return dir
	}

	dir := setup()
	asked := false
	err := Standalone(context.Background(), "2.1.0", dir, func() error {
		asked = true
		if read(filepath.Join(dir, "Spytify.exe")) != "old app" {
			t.Error("a file moved before the recorder closed")
		}
		return nil
	})
	if err != nil || !asked {
		t.Fatalf("asked %v: %v", asked, err)
	}
	for file, want := range map[string]string{"Spytify.exe": "new app", "opengl/opengl32.dll": "new gl", "NEW.txt": "added", "mine.txt": "mine"} {
		if got := read(filepath.Join(dir, file)); got != want {
			t.Errorf("%s holds %q, want %q", file, got, want)
		}
	}
	if !Pending(dir) || Clean(dir) != nil || Pending(dir) {
		t.Error("the old files are not cleaned up")
	}

	// A recording that began meanwhile: nothing changes.
	dir = setup()
	busy := errors.New("recording")
	if err := Standalone(context.Background(), "2.1.0", dir, func() error { return busy }); !errors.Is(err, busy) {
		t.Errorf("got %v", err)
	}
	if read(filepath.Join(dir, "Spytify.exe")) != "old app" || Pending(dir) {
		t.Error("a refused update left something behind")
	}
}

func TestAnUpdateNotOursIsRefused(t *testing.T) {
	name := ZipName("2.1.0")
	good := zipOf(t, map[string]string{"x/Spytify.exe": "new"})
	for what, spoil := range map[string]func(files map[string][]byte, sign func([]byte) []byte){
		"another file under the name": func(f map[string][]byte, _ func([]byte) []byte) { f[name] = []byte("evil") },
		"a list not signed":           func(f map[string][]byte, _ func([]byte) []byte) { delete(f, "SHA256SUMS.sig") },
		"another key": func(f map[string][]byte, _ func([]byte) []byte) {
			_, k, _ := ed25519.GenerateKey(nil)
			f["SHA256SUMS.sig"] = ed25519.Sign(k, f["SHA256SUMS"])
		},
		"an older release's list": func(f map[string][]byte, sign func([]byte) []byte) {
			f["SHA256SUMS"] = sums(map[string][]byte{ZipName("2.0.0"): good})
			f["SHA256SUMS.sig"] = sign(f["SHA256SUMS"])
		},
	} {
		files := map[string][]byte{name: good}
		sign := release(t, "2.1.0", files)
		files["SHA256SUMS"] = sums(files)
		files["SHA256SUMS.sig"] = sign(files["SHA256SUMS"])
		spoil(files, sign)
		dir := t.TempDir()
		if _, _, err := Fetch(context.Background(), "2.1.0", name, dir); err == nil {
			t.Errorf("%s: taken", what)
		}
		if read(filepath.Join(dir, name)) != "" {
			t.Errorf("%s: the file was kept", what)
		}
	}
	files := map[string][]byte{}
	release(t, "2.1.0-alpha.1", files)
	if _, _, err := Fetch(context.Background(), "2.1.0-alpha.1", ZipName("2.1.0-alpha.1"), t.TempDir()); err == nil {
		t.Error("a pre-release was taken")
	}
	Key = ""
	if _, _, err := Fetch(context.Background(), "2.1.0", name, t.TempDir()); err == nil {
		t.Error("a build with no key updated")
	}
}

func TestAZipCannotLeaveItsFolder(t *testing.T) {
	for _, name := range []string{"x/../../evil.txt", "evil.txt", "x//../../evil.txt"} {
		dir := t.TempDir()
		z := filepath.Join(dir, "u.zip")
		if err := os.WriteFile(z, zipOf(t, map[string]string{name: "evil"}), 0o600); err != nil {
			t.Fatal(err)
		}
		if Unpack(z, filepath.Join(dir, "in", "new")) == nil {
			t.Errorf("%q was unpacked", name)
		}
	}
}

func TestAFailedSwapPutsEverythingBack(t *testing.T) {
	dir := t.TempDir()
	from, old := filepath.Join(dir, Folder, "new"), filepath.Join(dir, Folder, "old")
	write(t, filepath.Join(from, "a.exe"), "new a")
	write(t, filepath.Join(from, "z", "b.dll"), "new b")
	write(t, filepath.Join(dir, "a.exe"), "old a")
	// A file where the folder z must go: b.dll cannot be moved in.
	write(t, filepath.Join(dir, "z"), "a file")
	if Swap(from, dir, old) == nil {
		t.Fatal("no error")
	}
	if got := read(filepath.Join(dir, "a.exe")); got != "old a" {
		t.Errorf("a.exe holds %q after a failed update", got)
	}
}
