package main

import (
	"debug/pe"
	"encoding/binary"
	"encoding/xml"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestImportsFrom(t *testing.T) {
	// As debug/pe lists them: Spytify.exe before the go-gl/gl swap.
	syms := []string{"BitBlt:GDI32.dll", "wglGetProcAddress:OPENGL32.dll", "LoadLibraryA:KERNEL32.dll", "glFinish:opengl32.dll"}
	if got := importsFrom(syms, "opengl32.dll"); !slices.Equal(got, []string{"wglGetProcAddress", "glFinish"}) {
		t.Errorf("from opengl32.dll: %v", got)
	}
	if got := importsFrom(syms[:1], "opengl32.dll"); len(got) != 0 {
		t.Errorf("from opengl32.dll, with none: %v", got)
	}
}

// The capture helper as it was: LoadLibraryW(L"Mmdevapi.dll"), with no
// SetDefaultDllDirectories.
func TestLoadersByName(t *testing.T) {
	syms := []string{"CoCreateInstance:ole32.dll", "LoadLibraryW:KERNEL32.dll", "LoadLibraryExW:KERNEL32.dll", "GetProcAddress:KERNEL32.dll"}
	if got := loadersByName(importsFrom(syms, "kernel32.dll")); !slices.Equal(got, []string{"LoadLibraryW"}) {
		t.Errorf("loadersByName = %q, want LoadLibraryW", got)
	}
	if got := loadersByName(importsFrom(syms[2:], "kernel32.dll")); len(got) != 0 {
		t.Errorf("LoadLibraryExW counted: %q", got)
	}
	// As the helper is now, built with a CRT that loads advapi32.dll by name.
	fixed := append(syms, "SetDefaultDllDirectories:KERNEL32.dll")
	if got := loadersByName(importsFrom(fixed, "kernel32.dll")); len(got) != 0 {
		t.Errorf("LoadLibraryW counted with SetDefaultDllDirectories: %q", got)
	}
}

func TestOverlay(t *testing.T) {
	section := func(offset, size uint32) *pe.Section {
		return &pe.Section{SectionHeader: pe.SectionHeader{Offset: offset, Size: size}}
	}
	// spytify-tap.exe in 2.0.1, as MinGW's g++ linked it without -s: its
	// last section ends at 495104, then 333998 bytes of COFF symbol table.
	// .bss has no raw data, at offset 0.
	tap := []*pe.Section{section(1536, 178176), section(0, 0), section(493056, 2048)}
	if got := overlay(829102, tap); got != 333998 {
		t.Errorf("the 2.0.1 tap: %d bytes past the last section, want 333998", got)
	}
	if got := overlay(495104, tap); got != 0 {
		t.Errorf("a stripped tap: %d bytes past the last section, want 0", got)
	}
}

// table is an IMAGE_RESOURCE_DIRECTORY of numbered entries: each id points
// to a subtable at its offset, or to a resource when the offset is 0.
func table(entries ...[2]uint32) []byte {
	b := make([]byte, 16, 16+8*len(entries))
	binary.LittleEndian.PutUint16(b[14:], uint16(len(entries)))
	for _, e := range entries {
		target := e[1]
		if target != 0 {
			target |= 1 << 31
		}
		b = binary.LittleEndian.AppendUint32(b, e[0])
		b = binary.LittleEndian.AppendUint32(b, target)
	}
	return b
}

func TestCountResources(t *testing.T) {
	// Types at 0 (40 bytes); 2 icons at 40 (32), 1 group at 72 (24), 1
	// version at 96 (24).
	var dir []byte
	dir = append(dir, table([2]uint32{rtIcon, 40}, [2]uint32{rtGroupIcon, 72}, [2]uint32{rtVersion, 96})...)
	dir = append(dir, table([2]uint32{1, 0}, [2]uint32{2, 0})...)
	dir = append(dir, table([2]uint32{1, 0})...)
	dir = append(dir, table([2]uint32{1, 0})...)

	got, err := countResources(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uint32]int{rtIcon: 2, rtGroupIcon: 1, rtVersion: 1}
	if !maps.Equal(got, want) {
		t.Errorf("counts %v, want %v", got, want)
	}

	if got, err := countResources(table()); err != nil || len(got) != 0 {
		t.Errorf("an empty directory: %v, %v; want no resources", got, err)
	}
	for _, n := range []int{10, 50, 100} {
		if _, err := countResources(dir[:n]); err == nil {
			t.Errorf("a directory cut at %d bytes was read", n)
		}
	}
}

// A manifest Windows cannot read stops the program before main ("the
// side-by-side configuration is incorrect"), which checkexe, counting
// resources, would not see.
func TestManifestsRead(t *testing.T) {
	for _, name := range []string{"spytify.manifest", "helper.manifest"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "..", "windows", name))
		if err != nil {
			t.Fatal(err)
		}
		var m struct {
			XMLName xml.Name `xml:"urn:schemas-microsoft-com:asm.v1 assembly"`
			Level   struct {
				Level string `xml:"level,attr"`
			} `xml:"urn:schemas-microsoft-com:asm.v3 trustInfo>security>requestedPrivileges>requestedExecutionLevel"`
		}
		if err := xml.Unmarshal(data, &m); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if m.Level.Level != "asInvoker" {
			t.Errorf("%s: execution level %q, want asInvoker", name, m.Level.Level)
		}
	}
}

// The download's folder as build-windows.sh leaves it passes; a test tool
// built into it, or any program below it, fails.
func TestTheDownloadHoldsOnlyTheShippedPrograms(t *testing.T) {
	dir := t.TempDir()
	write := func(rel string) {
		t.Helper()
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("MZ"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range []string{"Spytify.exe", "spytifyd.exe", "spytify-cli.exe", "spytify-tap.exe", "ffmpeg.exe", "README.md", "LICENSE", "opengl/opengl32.dll", "opengl/libgallium_wgl.dll", "opengl/README.txt"} {
		write(f)
	}
	if extra, err := extraPrograms(dir); err != nil || len(extra) != 0 {
		t.Fatalf("the download as built: %q, %v", extra, err)
	}
	write("fakeplayer.exe")
	write("opengl/spytifyd.exe")
	write("tools/run.CMD")
	extra, err := extraPrograms(dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"fakeplayer.exe", "opengl/spytifyd.exe", "tools/run.CMD"}; !slices.Equal(extra, want) {
		t.Errorf("extraPrograms = %q, want %q", extra, want)
	}
}

// spytifyd.exe built as scripts/build-windows.sh builds it, with -tags
// release, holds none of the fake player of spytifyd --fake. Built without
// the tag, it holds it, and checkexe refuses it.
func TestTheFakePlayerDoesNotShip(t *testing.T) {
	dir := t.TempDir()
	build := func(name string, tags ...string) string {
		t.Helper()
		exe := filepath.Join(dir, name)
		args := append([]string{"build", "-trimpath", "-ldflags", "-s -w", "-o", exe}, tags...)
		cmd := exec.Command("go", append(args, "../../../cmd/spytifyd")...)
		cmd.Env = append(os.Environ(), "GOOS=windows", "GOARCH=amd64", "CGO_ENABLED=0")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %s: %v\n%s", strings.Join(tags, " "), err, out)
		}
		return exe
	}

	dev := build("dev.exe")
	if n, err := fakePlayer(dev); err != nil || n == 0 {
		t.Errorf("built without -tags release: %d names of the fake player, %v; want some", n, err)
	}
	if _, err := check(dev, true); err == nil || !strings.Contains(err.Error(), "holds the fake player") {
		t.Errorf("checkexe -helper on a build without -tags release: %v", err)
	}
	if n, err := fakePlayer(build("spytifyd.exe", "-tags", "release")); err != nil || n != 0 {
		t.Errorf("built with -tags release: %d names of the fake player, %v; want none", n, err)
	}
}
