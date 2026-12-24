package place

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// defenderNames are how code would name Windows Defender's settings: its
// registry keys, Controlled folder access's value, and the PowerShell
// commands that read them.
var defenderNames = []string{"windows defender", "exploit guard", "controlledfolderaccess", "mppreference", "mpcomputerstatus"}

// No code reads Windows Defender's settings, as each launch did to say
// whether Controlled folder access was on (#667): an unsigned program that
// reads its antivirus's settings as it starts, then sends data out, is
// what behavior shields take for malware looking around (#808). A string
// of the program's code that names them fails here.
func TestNoCodeNamesWindowsDefendersSettings(t *testing.T) {
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	files := 0
	for _, dir := range []string{"cmd", "internal", "pkg"} {
		err := filepath.WalkDir(filepath.Join(root, dir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
				return err
			}
			f, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
			if err != nil {
				return err
			}
			files++
			ast.Inspect(f, func(n ast.Node) bool {
				lit, ok := n.(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				s, _ := strconv.Unquote(lit.Value)
				s = strings.ToLower(s)
				for _, name := range defenderNames {
					if strings.Contains(s, name) {
						t.Errorf("%s: %s names Windows Defender's settings", fset.Position(lit.Pos()), lit.Value)
						break
					}
				}
				return true
			})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if files < 100 {
		t.Fatalf("read %d files under %s: not the module's", files, root)
	}
}
