//go:build pdfgo_slim

package pdf

import "github.com/dh-kam/pdf-go/internal/domain/entity"

// parseMetadata is a no-op in pdfgo_slim (WASM) builds to avoid linking XMP/XML
// regex parsers into the browser renderer binary and to speed up OpenBytes.
func parseMetadata(_ *entity.Document) error {
	return nil
}
