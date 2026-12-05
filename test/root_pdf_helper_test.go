package test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func rootTestPDFPath(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve current test file via runtime.Caller")
	}
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), ".."))
	pdfPath := filepath.Join(repoRoot, "test.pdf")
	if _, err := os.Stat(pdfPath); err != nil {
		if os.IsNotExist(err) {
			t.Skipf("root debug fixture is absent: %s", pdfPath)
		}
		t.Fatalf("stat root debug fixture: %v", err)
	}
	return pdfPath
}
