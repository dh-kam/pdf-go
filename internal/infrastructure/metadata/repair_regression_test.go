package metadataparser

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestMetadataParserRepairUTF16BEProducesValidHexEntities(t *testing.T) {
	p := NewMetadataParser("")
	// Ghostscript-style UTF-16BE: BOM (\376\377) + "A" (\000\101) + U+00E9 (\000\351) + U+D55C (\325\134)
	raw := `junk<x><dc:title>\376\377\000\101\000\351\325\134</dc:title></x>`
	repaired := p.repair(raw)
	assert.Equal(t, `<x><dc:title>A&#x00E9;&#xD55C;</dc:title></x>`, repaired)
}
