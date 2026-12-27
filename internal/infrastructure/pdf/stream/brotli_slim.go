//go:build pdfgo_slim

// Package stream provides PDF stream handling and filtering.
package stream

import "fmt"

// DecodeBrotli is disabled in pdfgo_slim (WASM) builds to avoid pulling
// github.com/andybalholm/brotli (which transitively imports net/http and crypto/tls).
func DecodeBrotli(input []byte) ([]byte, error) {
	if len(input) == 0 {
		return []byte{}, nil
	}
	return nil, fmt.Errorf("brotli decode failed: disabled in slim build")
}

// BrotliDecoder implements the Decoder interface for Brotli decompression.
type BrotliDecoder struct{}

// Decode decodes Brotli-compressed data.
func (d *BrotliDecoder) Decode(data []byte) ([]byte, error) {
	return DecodeBrotli(data)
}

// BrotliDecoderFactory creates BrotliDecoder instances.
type BrotliDecoderFactory struct{}

// CreateDecoder creates a new BrotliDecoder.
func (f *BrotliDecoderFactory) CreateDecoder() (Decoder, error) {
	return &BrotliDecoder{}, nil
}
