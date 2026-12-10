package query

import (
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// forbiddenImportPrefixes lists import path prefixes the query layer may
// never link against. The "net/http" prefix also covers every subpackage
// such as net/http/httptest.
var forbiddenImportPrefixes = []string{
	"net/http",
}

// checkFileImports fails the test when a production file imports a
// forbidden package prefix.
func checkFileImports(t *testing.T, fset *token.FileSet, file string) {
	t.Helper()

	src, err := parser.ParseFile(fset, file, nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}

	for _, imp := range src.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		for _, prefix := range forbiddenImportPrefixes {
			if strings.HasPrefix(path, prefix) {
				t.Errorf("%s imports %s -> the query layer must not know net/http", file, path)
			}
		}
	}
}

// prodGoFiles lists the package's production Go files: the directory's
// non-test files plus any sub-package's (a future query/<sub>/ directory
// cannot quietly reopen the edge).
func prodGoFiles(t *testing.T) []string {
	t.Helper()

	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("read package dir: %v", err)
	}

	files := make([]string, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}

		files = append(files, name)
	}

	subdirFiles, err := filepath.Glob("*/*.go")
	if err != nil {
		t.Fatalf("glob subdirs: %v", err)
	}

	for _, file := range subdirFiles {
		if !strings.HasSuffix(file, "_test.go") {
			files = append(files, file)
		}
	}

	return files
}

// The query layer must never import net/http (the ratified 2026-11-20
// split moved request parsing to internal/web, see queries.go: "nothing
// here knows net/http"). Handlers there parse HTTP and then call these
// queries; one net/http import would let request shapes creep into the
// read model and re-couple it to the transport. Test files may still use
// httptest, so this guard skips _test.go files.
func TestQueryProdFilesNeverImportNetHTTP(t *testing.T) {
	fset := token.NewFileSet()

	for _, file := range prodGoFiles(t) {
		checkFileImports(t, fset, file)
	}
}
