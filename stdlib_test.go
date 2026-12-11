package fcm_test

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRootPackageUsesStdlibOnly guards the security and 386 boundary of the
// root fcm package: production files must import only the Go standard library.
func TestRootPackageUsesStdlibOnly(t *testing.T) {
	t.Parallel()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}

	fset := token.NewFileSet()
	checked := 0
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, filepath.Join(".", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		checked++
		for _, imp := range file.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			firstSeg, _, _ := strings.Cut(path, "/")
			if strings.Contains(firstSeg, ".") {
				t.Errorf("%s imports non-stdlib package %q; root fcm package must stay stdlib-only", name, path)
			}
		}
	}
	if checked == 0 {
		t.Fatal("expected at least one root Go source file")
	}
}
