package wingui

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// TestImportsOnlyGuiFormAndTheStandardLibrary holds the package to its
// boundary: of frostroot it imports gui, for Commands and its types, and
// form, and nothing outside the standard library, so that every decision
// stays in cli and no dependency comes in with the window.
func TestImportsOnlyGuiFormAndTheStandardLibrary(t *testing.T) {
	names, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	allowed := map[string]bool{"frostroot/internal/gui": true, "frostroot/internal/form": true}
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
			if !standard && !allowed[path] {
				t.Errorf("%s imports %s; wingui imports only frostroot/internal/gui, frostroot/internal/form and the standard library", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("no source file was checked")
	}
}
