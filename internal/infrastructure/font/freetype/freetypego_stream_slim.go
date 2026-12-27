//go:build pdfgo_slim

package freetype

import (
	ftapi "github.com/dh-kam/freetype-go/api"
	ftcore "github.com/dh-kam/freetype-go/core"
)

// freeTypeGoStream skips WOFF/WOFF2 decompression in slim/WASM builds
// (PDF embedded fonts per ISO 32000-1 are never WOFF containers), avoiding
// pulling freetype-go/helper -> brotli -> net/http + crypto/tls into WASM.
func freeTypeGoStream(fontData []byte) ftapi.Stream {
	return ftcore.NewMemoryStream(fontData)
}
