package pdf_test

import (
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMain(m *testing.M) {
	if os.Getenv("PDF_RUN_POPPLER_PROBES") != "1" && !hasTestSkipArg(os.Args[1:]) {
		_ = flag.Set("test.skip", "Poppler|Probe|SurfaceAcrossSampleCorpusAllPages|ZeroVsPositiveSubpixelYOffsetContract")
	}
	os.Exit(m.Run())
}

func rootTestPDFPath(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("failed to resolve current test file via runtime.Caller")
	}
	// test/integration/pdf -> repo root
	repoRoot := filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", "..", ".."))
	pdfPath := filepath.Join(repoRoot, "test.pdf")
	if _, err := os.Stat(pdfPath); err != nil {
		if os.IsNotExist(err) {
			t.Skipf("root debug fixture is absent: %s", pdfPath)
		}
		t.Fatalf("stat root debug fixture: %v", err)
	}
	return pdfPath
}

func requirePopplerProbeOptIn(t *testing.T) {
	t.Helper()
	if os.Getenv("PDF_RUN_POPPLER_PROBES") != "1" {
		t.Skip("set PDF_RUN_POPPLER_PROBES=1 to run Poppler-backed probe tests")
	}
}

func requireFullSampleCorpusOptIn(t *testing.T) {
	t.Helper()
	if os.Getenv("PDF_RUN_FULL_SAMPLE_CORPUS") != "1" {
		t.Skip("set PDF_RUN_FULL_SAMPLE_CORPUS=1 to run full sample-corpus all-pages tests")
	}
}

func hasTestSkipArg(args []string) bool {
	for _, arg := range args {
		if arg == "-skip" || arg == "-test.skip" || strings.HasPrefix(arg, "-skip=") || strings.HasPrefix(arg, "-test.skip=") {
			return true
		}
	}
	return false
}
