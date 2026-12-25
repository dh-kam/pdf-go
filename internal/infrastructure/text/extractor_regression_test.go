package text

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseToUnicodeCMap_MultipleBFRangeEntriesAndBoundsSafety(t *testing.T) {
	cmapData := []byte(`
3 beginbfrange
<0001> <0002> <0041>
<0003> <0004> [<0043> <0044>]
<0005> <0006> <0045>
endbfrange
`)
	mapper := parseToUnicodeCMap(cmapData)
	require.NotNil(t, mapper)

	decoded, ok := mapper.Decode([]byte{0x00, 0x01, 0x00, 0x02, 0x00, 0x03, 0x00, 0x04, 0x00, 0x05, 0x00, 0x06})
	require.True(t, ok)
	assert.Equal(t, "ABCDEF", decoded)

	// Malformed huge / MaxUint32 range must not wrap around or OOM.
	malicious := []byte(`
1 beginbfrange
<00000000> <FFFFFFFF> <0041>
endbfrange
`)
	bounded := parseToUnicodeCMap(malicious)
	require.NotNil(t, bounded)
}

func TestExtractTextFromBytes_GraphicsOperatorsDoNotPoisonFontOperands(t *testing.T) {
	cmapData := []byte(`
1 beginbfchar
<01> <0048>
<02> <0069>
endbfchar
`)
	mapper := parseToUnicodeCMap(cmapData)
	require.NotNil(t, mapper)

	content := []byte("q 0 0 0 rg 1 0 0 1 72 720 cm BT 0.5 0.2 0.1 rg /F1 12 Tf <0102> Tj ET Q")
	text := extractTextFromBytes(content, map[string]*fontTextMapping{
		"F1": {toUnicode: mapper},
	})
	assert.Equal(t, "Hi", text)
}
