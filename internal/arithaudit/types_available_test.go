package arithaudit

import (
	"go/importer"
	"testing"
)

func requireStandardLibraryTypes(t *testing.T) {
	t.Helper()
	if _, err := importer.Default().Import("strconv"); err != nil {
		t.Fatalf("standard-library export data is unavailable, so imported types cannot be resolved: %v", err)
	}
}
