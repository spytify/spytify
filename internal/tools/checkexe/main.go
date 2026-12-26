// Command checkexe checks that Windows executables carry what Explorer,
// shortcuts and Task Manager read from them, an icon and version
// information, and that they do not link opengl32.dll: Spytify.exe loads
// it itself, so that it can load Mesa's first when no graphics driver
// offers OpenGL (internal/ui/opengl). It also checks that they carry a
// manifest, that nothing follows their last section and that they export
// nothing: antivirus engines take a program with no version information
// or manifest for commodity malware, and the rest for a hidden payload and
// a loader's entry points. It fails a program that holds the fake player
// of spytifyd --fake (internal/fake), which the script leaves out with
// -tags release. With -helper, for the binaries with no icon, all but the
// icon and opengl32.dll, and that one importing LoadLibraryA or
// LoadLibraryW, which look for a DLL in the program's folder first,
// imports SetDefaultDllDirectories too.
// scripts/build-windows.sh runs it on every binary it builds, then, with
// -folder, on the folder that becomes the download: that one fails if the
// folder holds a program other than the shipped ones, so a test tool such
// as cmd/fakeplayer never ships:
//
//	go run ./internal/tools/checkexe bin/windows/Spytify.exe
//	go run ./internal/tools/checkexe -helper bin/windows/spytify-tap.exe
//	go run ./internal/tools/checkexe -folder bin/windows
//
// An Authenticode signature ends a signed program, past its last section,
// and is not counted there. The release workflow checks the signed
// programs again with -signed, which also fails a program that carries no
// signature.
package main

import (
	"bytes"
	"debug/pe"
	"encoding/binary"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Resource types (RT_*).
const (
	rtIcon      = 3
	rtGroupIcon = 14
	rtVersion   = 16
	rtManifest  = 24
)

func main() {
	helper := flag.Bool("helper", false, "a helper, with no icon and nothing to draw: skip the icon and opengl32.dll")
	folder := flag.String("folder", "", "the download's folder: fail if it holds a program other than the shipped ones")
	signed := flag.Bool("signed", false, "fail a program that carries no Authenticode signature")
	flag.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: checkexe [-helper] [-signed] file.exe... | checkexe -folder dir")
	}
	flag.Parse()
	if *folder != "" && flag.NArg() == 0 {
		extra, err := extraPrograms(*folder)
		switch {
		case err != nil:
			fmt.Fprintf(os.Stderr, "checkexe: %s: %v\n", *folder, err)
			os.Exit(1)
		case len(extra) > 0:
			fmt.Fprintf(os.Stderr, "checkexe: %s holds %s, which the download does not ship: only %s go in it\n", *folder, strings.Join(extra, ", "), strings.Join(shipped, ", "))
			os.Exit(1)
		}
		fmt.Printf("%s: no program but %s\n", filepath.Base(*folder), strings.Join(shipped, ", "))
		return
	}
	if flag.NArg() == 0 {
		flag.Usage()
		os.Exit(2)
	}
	failed := false
	for _, path := range flag.Args() {
		found, err := check(path, *helper, *signed)
		if err != nil {
			fmt.Fprintf(os.Stderr, "checkexe: %s: %v\n", path, err)
			failed = true
			continue
		}
		fmt.Printf("%s: %s\n", filepath.Base(path), found)
	}
	if failed {
		os.Exit(1)
	}
}

// shipped are the programs of the Windows download, at the top of its
// folder, and its uninstaller, packaging/uninstall.cmd, which the release
// workflow puts there.
var shipped = []string{"Spytify.exe", "spytifyd.exe", "spytify-cli.exe", "spytify-tap.exe", "ffmpeg.exe", "uninstall.cmd"}

// programExts are the extensions of files Windows runs when they are
// opened.
var programExts = []string{".exe", ".com", ".scr", ".bat", ".cmd", ".ps1", ".msi"}

// extraPrograms lists the programs in dir or below it, other than the
// shipped ones at its top, relative to dir.
func extraPrograms(dir string) ([]string, error) {
	var extra []string
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		if !slices.Contains(programExts, strings.ToLower(filepath.Ext(path))) {
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		if rel == d.Name() && slices.ContainsFunc(shipped, func(s string) bool { return strings.EqualFold(s, rel) }) {
			return nil
		}
		extra = append(extra, filepath.ToSlash(rel))
		return nil
	})
	return extra, err
}

// check runs the checks on the file at path and says what they found.
// With signed, the file must carry an Authenticode signature.
func check(path string, helper, signed bool) (string, error) {
	n, sig, err := trailing(path)
	if err != nil {
		return "", err
	}
	if n > 0 {
		return "", fmt.Errorf("%d bytes past its last section, which antivirus engines read as a hidden payload: link it stripped (-s)", n)
	}
	if signed && sig == 0 {
		return "", errors.New("no Authenticode signature")
	}
	found, err := checkRest(path, helper)
	if err != nil || sig == 0 {
		return found, err
	}
	return fmt.Sprintf("%s, an Authenticode signature of %d bytes", found, sig), nil
}

// checkRest runs the checks that follow the one on what ends the file.
func checkRest(path string, helper bool) (string, error) {
	dir, err := directory(path, pe.IMAGE_DIRECTORY_ENTRY_EXPORT)
	if err != nil {
		return "", err
	}
	if dir.VirtualAddress != 0 {
		return "", fmt.Errorf("an export table of %d bytes, which antivirus engines read as a loader's entry points: clear it with noexports", dir.Size)
	}
	fakes, err := fakePlayer(path)
	if err != nil {
		return "", err
	}
	if fakes > 0 {
		return "", fmt.Errorf("holds the fake player of spytifyd --fake, %d names of %s: build it with -tags release", fakes, strings.TrimSuffix(fakeCode, "."))
	}
	if helper {
		loaders, err := bareLoaders(path)
		if err != nil {
			return "", err
		}
		if len(loaders) > 0 {
			return "", fmt.Errorf("imports %s, which looks for a DLL in the program's folder first, and not SetDefaultDllDirectories: call it with LOAD_LIBRARY_SEARCH_SYSTEM32 first thing", strings.Join(loaders, ", "))
		}
	}
	counts, err := resources(path)
	if err != nil {
		return "", err
	}
	if counts[rtVersion] == 0 || counts[rtManifest] == 0 {
		return "", fmt.Errorf("%d version resources, %d manifests: unsigned, a program without them looks like commodity malware", counts[rtVersion], counts[rtManifest])
	}
	if helper {
		return "version information, a manifest, nothing past the last section, no exports, no fake player, no DLL search in its folder", nil
	}
	if counts[rtGroupIcon] == 0 || counts[rtIcon] == 0 {
		return "", fmt.Errorf("%d icon groups, %d icon images", counts[rtGroupIcon], counts[rtIcon])
	}
	gl, err := linked(path, "opengl32.dll")
	if err != nil {
		return "", err
	}
	if len(gl) > 0 {
		return "", fmt.Errorf("links opengl32.dll for %s: build it with scripts/build-windows.sh's go-gl/gl", strings.Join(gl, ", "))
	}
	return fmt.Sprintf("an icon of %d images, version information, a manifest, opengl32.dll not linked, nothing past the last section, no exports, no fake player", counts[rtIcon]), nil
}

// fakeCode begins the name of each function of internal/fake, the
// scripted player of spytifyd --fake, which a Go program keeps for its
// stack traces, stripped or not.
const fakeCode = "github.com/spytify/spytify/internal/fake."

// fakePlayer counts the names of internal/fake's functions in the file at
// path: a build of spytifyd without -tags release holds the fake player.
func fakePlayer(path string) (int, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	return bytes.Count(b, []byte(fakeCode)), nil
}

// directory reads entry i of the data directories of the PE file at path.
func directory(path string, i int) (pe.DataDirectory, error) {
	f, err := pe.Open(path)
	if err != nil {
		return pe.DataDirectory{}, err
	}
	defer f.Close()
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return h.DataDirectory[i], nil
	case *pe.OptionalHeader32:
		return h.DataDirectory[i], nil
	}
	return pe.DataDirectory{}, errors.New("no optional header")
}

// trailing counts the bytes of the file at path past the end of its last
// section, an overlay, as antivirus engines call it, and the size of its
// Authenticode signature, 0 when it has none.
func trailing(path string) (overlaid int64, signature uint32, err error) {
	f, err := pe.Open(path)
	if err != nil {
		return 0, 0, err
	}
	defer f.Close()
	fi, err := os.Stat(path)
	if err != nil {
		return 0, 0, err
	}
	var cert pe.DataDirectory
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		cert = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	case *pe.OptionalHeader32:
		cert = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_SECURITY]
	}
	if cert.Size > 0 {
		r, err := os.Open(path)
		if err != nil {
			return 0, 0, err
		}
		defer r.Close()
		head := make([]byte, 8)
		if _, err := r.ReadAt(head, int64(cert.VirtualAddress)); err != nil {
			return 0, 0, fmt.Errorf("its certificate table, at %d: %v", cert.VirtualAddress, err)
		}
		if err := winCertificate(head, cert.Size); err != nil {
			return 0, 0, err
		}
	}
	return overlay(fi.Size(), f.Sections, cert), cert.Size, nil
}

// winCertificate checks the WIN_CERTIFICATE header that begins a
// certificate table of size bytes: its length (4 bytes), revision 2.0 and
// type PKCS#7 signed data (2 bytes each), as signtool, osslsigncode and
// signing services write an Authenticode signature.
func winCertificate(head []byte, size uint32) error {
	length := binary.LittleEndian.Uint32(head)
	revision := binary.LittleEndian.Uint16(head[4:])
	kind := binary.LittleEndian.Uint16(head[6:])
	if revision != 0x0200 || kind != 0x0002 || length <= 8 || length > size {
		return fmt.Errorf("a certificate table of %d bytes that holds no Authenticode signature (length %d, revision %#x, type %#x)", size, length, revision, kind)
	}
	return nil
}

// overlay is what a file of size bytes holds past the raw data of its
// sections. A linker that does not strip writes its COFF symbol table
// there. A signature goes there too, the certificate table that cert
// points to by its offset in the file: it is not counted when it ends the
// file, nor what pads the sections to the 8 bytes its table starts on.
func overlay(size int64, sections []*pe.Section, cert pe.DataDirectory) int64 {
	var end int64
	for _, s := range sections {
		end = max(end, int64(s.Offset)+int64(s.Size))
	}
	if at := int64(cert.VirtualAddress); cert.Size > 0 && at >= end && at+int64(cert.Size) == size {
		if at <= (end+7)&^7 {
			return 0
		}
		return at - end
	}
	return size - end
}

// resources counts the resources of each type in a PE file, from the
// resource directory its optional header points to, as Windows finds it.
func resources(path string) (map[uint32]int, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var dir pe.DataDirectory
	switch h := f.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		dir = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE]
	case *pe.OptionalHeader32:
		dir = h.DataDirectory[pe.IMAGE_DIRECTORY_ENTRY_RESOURCE]
	}
	if dir.VirtualAddress == 0 {
		return map[uint32]int{}, nil
	}
	for _, s := range f.Sections {
		if dir.VirtualAddress < s.VirtualAddress || dir.VirtualAddress >= s.VirtualAddress+s.VirtualSize {
			continue
		}
		data, err := s.Data()
		if err != nil {
			return nil, err
		}
		start := dir.VirtualAddress - s.VirtualAddress
		if int(start) > len(data) {
			return nil, errors.New("the resource directory is past its section's data")
		}
		return countResources(data[start:])
	}
	return nil, errors.New("no section holds the resource directory")
}

// countResources reads a resource directory: a table of types, each
// pointing to a table of the resources of that type.
func countResources(data []byte) (map[uint32]int, error) {
	types, err := dirEntries(data, 0)
	if err != nil {
		return nil, err
	}
	counts := map[uint32]int{}
	for _, t := range types {
		if !t.subdir {
			continue
		}
		names, err := dirEntries(data, t.offset)
		if err != nil {
			return nil, err
		}
		counts[t.id] += len(names)
	}
	return counts, nil
}

type dirEntry struct {
	id     uint32 // a type or a resource ID; high bit set for a name
	offset uint32 // from the start of the resource directory
	subdir bool
}

// dirEntries reads the IMAGE_RESOURCE_DIRECTORY at off: 16 bytes whose
// last two words count its named and its numbered entries, then 8 bytes
// per entry.
func dirEntries(data []byte, off uint32) ([]dirEntry, error) {
	if uint64(off)+16 > uint64(len(data)) {
		return nil, errors.New("a resource table is past the end of the directory")
	}
	n := int(binary.LittleEndian.Uint16(data[off+12:])) + int(binary.LittleEndian.Uint16(data[off+14:]))
	start := int(off) + 16
	if start+8*n > len(data) {
		return nil, errors.New("a resource table is past the end of the directory")
	}
	entries := make([]dirEntry, n)
	for i := range entries {
		e := data[start+8*i:]
		target := binary.LittleEndian.Uint32(e[4:])
		entries[i] = dirEntry{id: binary.LittleEndian.Uint32(e), offset: target &^ (1 << 31), subdir: target&(1<<31) != 0}
	}
	return entries, nil
}

// linked lists the functions a PE file imports from dll, which Windows
// loads with it before it runs.
func linked(path, dll string) ([]string, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	syms, err := f.ImportedSymbols()
	if err != nil {
		return nil, err
	}
	return importsFrom(syms, dll), nil
}

// bareLoaders lists the functions of kernel32.dll the PE file at path
// imports that load a DLL by name from the program's folder first, when it
// does not also import SetDefaultDllDirectories to keep that folder out.
func bareLoaders(path string) ([]string, error) {
	f, err := pe.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	syms, err := f.ImportedSymbols()
	if err != nil {
		return nil, err
	}
	return loadersByName(importsFrom(syms, "kernel32.dll")), nil
}

// loadersByName keeps LoadLibraryA and LoadLibraryW from functions, unless
// SetDefaultDllDirectories is one of them. LoadLibraryEx takes the folders
// to look in: Go's runtime passes LOAD_LIBRARY_SEARCH_SYSTEM32. MinGW's
// CRT imports LoadLibraryW for advapi32.dll, a KnownDLL, before main.
func loadersByName(functions []string) []string {
	var out []string
	for _, fn := range functions {
		switch fn {
		case "SetDefaultDllDirectories":
			return nil
		case "LoadLibraryA", "LoadLibraryW":
			out = append(out, fn)
		}
	}
	return out
}

// importsFrom keeps the imports, given as "function:DLL", from dll.
func importsFrom(syms []string, dll string) []string {
	var out []string
	for _, s := range syms {
		if i := strings.LastIndexByte(s, ':'); i >= 0 && strings.EqualFold(s[i+1:], dll) {
			out = append(out, s[:i])
		}
	}
	return out
}
