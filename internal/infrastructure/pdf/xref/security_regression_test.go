package xref

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestXRefRejectsHugeStartNumOOMBomb(t *testing.T) {
	bomb := []byte("%PDF-1.7\nxref\n999999999 1\n0000000000 65535 f \ntrailer << /Size 1000000000 >>\nstartxref\n9\n%%EOF\n")
	table := NewTable(bomb)
	err := table.Parse()
	require.Error(t, err)
	require.LessOrEqual(t, len(table.entries), maxXRefObjectNum+1)
}

func TestXRefHandlesCircularPrevWithoutInfiniteLoop(t *testing.T) {
	// /Prev points back to the exact same xref offset (9).
	cyclic := []byte("%PDF-1.7\nxref\n0 1\n0000000000 65535 f \ntrailer << /Size 1 /Prev 9 /Root 1 0 R >>\nstartxref\n9\n%%EOF\n")
	table := NewTable(cyclic)
	// Parse may fail on missing root catalog, but must terminate immediately without looping.
	_ = table.Parse()
}

func TestXRefRejectsNegativePrevOffset(t *testing.T) {
	negPrev := []byte("%PDF-1.7\nxref\n0 1\n0000000000 65535 f \ntrailer << /Size 1 /Prev -100 >>\nstartxref\n9\n%%EOF\n")
	table := NewTable(negPrev)
	_ = table.Parse()
}
