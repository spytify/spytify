// Package update fetches a release and puts it in place of the one that
// runs, on Windows, once the user asked for it (internal/ui).
//
// It is built so that neither a user nor security software has to take it on
// trust:
//   - Files come from this project's own releases on GitHub, over HTTPS.
//   - SHA256SUMS is signed with a key that only the release workflow has,
//     and the public half is in the app: a file someone else put on the
//     release, or on the way, is refused. A build with no key updates
//     nothing and leaves the user to the download page.
//   - Nothing runs from a temporary folder, no script and no helper program
//     does the work, and nothing is hidden, packed or left to start by itself.
package update

import (
	"archive/zip"
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/spytify/spytify/internal/safenet"
)

// Key is the public half of the key releases are signed with: an Ed25519
// key in base64, as openssl pkey -pubout gives it between its two lines.
// The release build sets it; empty, the app cannot update itself.
var Key string

// base is where the files of a release are; tests replace it.
var base = "https://github.com/spytify/spytify/releases/download/"

const (
	sumsFile = "SHA256SUMS"
	// maxFile is far above any release's size, about 100 MB.
	maxFile = 1 << 30
	// Folder, in the app's own, holds an update on its way: the new files,
	// then the old ones until the next start.
	Folder = ".update"
)

// ErrCancelled is what Run returns when the user said no to Windows.
var ErrCancelled = errors.New("the update was cancelled")

var official = regexp.MustCompile(`^v?\d+\.\d+(\.\d+)?$`)

// Official reports whether a release's tag is a full version, not a
// pre-release such as 2.1.0-alpha.1.
func Official(tag string) bool { return official.MatchString(tag) }

func publicKey() (ed25519.PublicKey, error) {
	der, err := base64.StdEncoding.DecodeString(Key)
	if err != nil {
		return nil, err
	}
	k, err := x509.ParsePKIXPublicKey(der)
	if err != nil {
		return nil, err
	}
	pub, ok := k.(ed25519.PublicKey)
	if !ok {
		return nil, errors.New("not an Ed25519 key")
	}
	return pub, nil
}

// Fetch downloads the file called name of the release tag into dir, checks
// it, and returns its path and its SHA-256. The names hold the version, so
// an older release's signed list cannot stand for this one's.
func Fetch(ctx context.Context, tag, name, dir string) (file, sum string, err error) {
	if !Official(tag) || !strings.Contains(name, "-"+strings.TrimPrefix(tag, "v")+"-") {
		return "", "", fmt.Errorf("%s is not a file of release %s", name, tag)
	}
	pub, err := publicKey()
	if err != nil {
		return "", "", fmt.Errorf("the update key: %w", err)
	}
	var sums, sig bytes.Buffer
	if err := get(ctx, tag, sumsFile, &sums, 1<<20); err != nil {
		return "", "", err
	}
	if err := get(ctx, tag, sumsFile+".sig", &sig, 1<<10); err != nil {
		return "", "", err
	}
	if !ed25519.Verify(pub, sums.Bytes(), sig.Bytes()) {
		return "", "", errors.New("the release is not signed with Spytify's key: nothing was installed")
	}
	want := sumOf(&sums, name)
	if want == "" {
		return "", "", fmt.Errorf("the release has no %s", name)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", err
	}
	file = filepath.Join(dir, name)
	f, err := os.Create(file)
	if err != nil {
		return "", "", err
	}
	h := sha256.New()
	err = get(ctx, tag, name, io.MultiWriter(f, h), maxFile)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil && hex.EncodeToString(h.Sum(nil)) != want {
		err = fmt.Errorf("%s does not match its checksum: nothing was installed", name)
	}
	if err != nil {
		os.Remove(file)
		return "", "", err
	}
	return file, want, nil
}

func get(ctx context.Context, tag, name string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+tag+"/"+name, nil)
	if err != nil {
		return err
	}
	resp, err := safenet.Client(0).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: GitHub answered %s", name, resp.Status)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err == nil && n > limit {
		err = fmt.Errorf("%s is larger than expected", name)
	}
	return err
}

// sumOf reads a name's checksum in what sha256sum printed.
func sumOf(sums io.Reader, name string) string {
	for s := bufio.NewScanner(sums); s.Scan(); {
		sum, file, ok := strings.Cut(s.Text(), " ")
		if ok && strings.TrimLeft(file, " *") == name && len(sum) == 2*sha256.Size {
			return sum
		}
	}
	return ""
}

// Unpack writes the files of a release's zip, all in one folder at its top,
// into dir without that folder.
func Unpack(file, dir string) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	for _, f := range z.File {
		if strings.HasSuffix(f.Name, "/") {
			continue
		}
		_, name, ok := strings.Cut(f.Name, "/")
		if !ok || path.Clean(f.Name) != f.Name || !filepath.IsLocal(filepath.FromSlash(name)) || !f.Mode().IsRegular() {
			return fmt.Errorf("the update has a file out of place: %q", f.Name)
		}
		if err := unpackOne(f, filepath.Join(dir, filepath.FromSlash(name))); err != nil {
			return err
		}
	}
	return nil
}

func unpackOne(f *zip.File, to string) error {
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	r, err := f.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	w, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o755)
	if err != nil {
		return err
	}
	n, err := io.Copy(w, io.LimitReader(r, maxFile+1))
	if cerr := w.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > maxFile {
		err = fmt.Errorf("%s is larger than expected", f.Name)
	}
	return err
}

// Swap puts the files of from in dir, and those they replace in old. Windows
// lets a running program's file be moved, not written over, so it works
// while the app runs. When one file cannot be moved, it puts everything back
// as it was. Files of the user's in dir stay where they are.
func Swap(from, dir, old string) (err error) {
	type move struct{ from, to string }
	var done []move
	defer func() {
		if err == nil {
			return
		}
		for i := len(done) - 1; i >= 0; i-- {
			if uerr := os.Rename(done[i].to, done[i].from); uerr != nil {
				err = errors.Join(err, uerr)
			}
		}
	}()
	rename := func(from, to string) error {
		if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
			return err
		}
		if err := os.Rename(from, to); err != nil {
			return err
		}
		done = append(done, move{from, to})
		return nil
	}
	return filepath.WalkDir(from, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		at := filepath.Join(dir, rel)
		if _, err := os.Lstat(at); err == nil {
			if err := rename(at, filepath.Join(old, rel)); err != nil {
				return err
			}
		} else if !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return rename(p, at)
	})
}

// Standalone downloads release tag's zip and puts it in place in the app's
// folder. ready is called once everything is downloaded and checked, before
// a file moves: it closes the recorder, or says no.
func Standalone(ctx context.Context, tag, dir string, ready func() error) error {
	work := filepath.Join(dir, Folder)
	if err := os.RemoveAll(work); err != nil {
		return err
	}
	ok := false
	defer func() {
		if !ok {
			os.RemoveAll(work)
		}
	}()
	file, _, err := Fetch(ctx, tag, ZipName(tag), work)
	if err != nil {
		return err
	}
	next := filepath.Join(work, "new")
	if err := Unpack(file, next); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(next, "Spytify.exe")); err != nil {
		return fmt.Errorf("the update has no app: %w", err)
	}
	if err := os.Remove(file); err != nil {
		return err
	}
	if err := ready(); err != nil {
		return err
	}
	if err := Swap(next, dir, filepath.Join(work, "old")); err != nil {
		return err
	}
	ok = true
	return nil
}

// ZipName and SetupName are the release's files for Windows.
func ZipName(tag string) string {
	return "spytify-" + strings.TrimPrefix(tag, "v") + "-windows-amd64.zip"
}
func SetupName(tag string) string {
	return "spytify-" + strings.TrimPrefix(tag, "v") + "-windows-setup.exe"
}

// Pending reports whether an update left its old files in dir: the app that
// starts is the new one, and the old one may still be closing.
func Pending(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, Folder))
	return dir != "" && err == nil
}

// Clean removes them.
func Clean(dir string) error { return os.RemoveAll(filepath.Join(dir, Folder)) }
