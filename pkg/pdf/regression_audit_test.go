package pdf

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func TestMovePageForwardOrder(t *testing.T) {
	doc := newDocument(entity.NewDocument(nil))
	doc.pageOrder = []int{0, 1, 2}

	require.NoError(t, doc.MovePage(0, 1))
	assert.Equal(t, []int{1, 0, 2}, doc.PageOrder())

	require.NoError(t, doc.MovePage(0, 2))
	assert.Equal(t, []int{0, 2, 1}, doc.PageOrder())
}

func TestParseBookmarkColorStringWithHighAlpha(t *testing.T) {
	assert.Equal(t, 0xFFFF0000, parseBookmarkColorString("#FFFF0000"))
	assert.Equal(t, 0xFF00FF00, parseBookmarkColorString("#8000FF00"))
	assert.Equal(t, 0xFF112233, parseBookmarkColorString("0xFF112233"))
}

func TestToRomanCapsHugeValues(t *testing.T) {
	assert.Equal(t, "MMMCMXCIX", toRoman(3999))
	assert.Equal(t, "2147483647", toRoman(2147483647))
}

func TestVerifySignatureStructureGuardsInt64Overflow(t *testing.T) {
	sig := &Signature{
		FieldName: "Sig1",
		Contents:  []byte{0x30, 0x82},
		ByteRange: []int64{0, 10, math.MaxInt64 - 5, 100},
	}
	v := verifySignatureStructure(sig, 1024)
	assert.False(t, v.ByteRangeValid)

	_, err := signedContentFromByteRange(make([]byte, 1024), sig.ByteRange)
	require.Error(t, err)
}
