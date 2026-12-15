package arithaudit

import (
	"go/parser"
	"go/token"
	"sync"
	"testing"
)

// Negative grammar fixtures deliberately omit surrounding declarations.
// They exercise generated syntax rules only and are never repository evidence.
func scanProofFixture(name string, source []byte) ([]Finding, error) {
	set := token.NewFileSet()
	file, err := parser.ParseFile(set, name, source, 0)
	if err != nil {
		return nil, err
	}
	return scanPublication(name, set, file, nil), nil
}

var repository = sync.OnceValues(func() (*snapshot, error) {
	return loadTree("../..", []string{"runtime", "registry", "ts24008", "ts36331", "ts44018", "ts44060"})
})

func auditSnapshot(t *testing.T) *snapshot {
	t.Helper()
	s, err := repository()
	if err != nil {
		t.Fatal(err)
	}
	return s
}
