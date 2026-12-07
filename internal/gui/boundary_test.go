package gui

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImportsOnlyFormAndTheStandardLibrary holds the package to its
// boundary: of frostroot it imports form alone, and nothing outside the
// standard library, so that the Charm libraries, go-toml, zstd, xz and
// x/crypto/ssh stay where they are, and every decision stays in cli.
func TestImportsOnlyFormAndTheStandardLibrary(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	files := token.NewFileSet()
	checked := 0
	for _, name := range names {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		source, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		parsed, err := parser.ParseFile(files, name, source, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		checked++
		for _, spec := range parsed.Imports {
			path, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				t.Fatal(err)
			}
			firstElement, _, _ := strings.Cut(path, "/")
			standard := !strings.Contains(firstElement, ".") && firstElement != "frostroot"
			if !standard && path != "frostroot/internal/form" {
				t.Errorf("%s imports %s; gui imports only frostroot/internal/form and the standard library", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source file was checked")
	}
}
