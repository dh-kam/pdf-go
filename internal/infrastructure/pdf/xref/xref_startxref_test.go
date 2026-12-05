package xref

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFindStartXRefAcceptsCarriageReturnOnlyAtEOF(t *testing.T) {
	data := []byte("%PDF-1.7\r1 0 obj\r<<>>\rendobj\rstartxref\r116\r%%EOF\r")
	table := NewTable(data)

	offset, err := table.findStartXRef()

	require.NoError(t, err)
	assert.Equal(t, uint64(116), offset)
}

func TestFindStartXRefAcceptsEOFImmediatelyAfterOffset(t *testing.T) {
	data := []byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\nstartxref\n42")
	table := NewTable(data)

	offset, err := table.findStartXRef()

	require.NoError(t, err)
	assert.Equal(t, uint64(42), offset)
}

func TestFindStartXRefAcceptsTrailingNullPaddingBeyond1024Bytes(t *testing.T) {
	data := append([]byte("%PDF-1.7\n1 0 obj\n<<>>\nendobj\nstartxref\n42\n%%EOF\n"), make([]byte, 4096)...)
	table := NewTable(data)

	offset, err := table.findStartXRef()

	require.NoError(t, err)
	assert.Equal(t, uint64(42), offset)
}

func TestTableParseFallsBackToObjectScanningWhenStartXRefMissing(t *testing.T) {
	data := []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog /Pages 2 0 R >>\nendobj\n2 0 obj\n<< /Type /Pages /Count 1 /Kids [3 0 R] >>\nendobj\n3 0 obj\n<< /Type /Page /Parent 2 0 R /MediaBox [0 0 100 100] >>\nendobj\n")
	table := NewTable(data)

	require.NoError(t, table.Parse())
	catalog, err := table.GetCatalog()
	require.NoError(t, err)
	require.NotNil(t, catalog)
}
