// Package stream provides PDF stream filter implementations.
package stream

import (
	"bytes"
	"compress/flate"
	"compress/zlib"
	"errors"
	"io"
	"sync"
)

const (
	defaultFlateMinBufferSize    = 1024
	maxFlateInitialGrowBytes     = 16 << 20  // Cap initial Grow hint at 16MB to prevent hint-spoofing OOM
	defaultMaxDecompressedBytes  = 256 << 20 // 256MB hard cap against decompression bombs
)

// ErrDecompressedSizeExceeded is returned when a stream expands beyond the configured safety cap.
var ErrDecompressedSizeExceeded = errors.New("stream: decompressed size exceeds safety limit")

var (
	zlibReaderPool  sync.Pool
	flateReaderPool sync.Pool
)

func init() {
	RegisterDecoder(FilterFlate, &FlateFactory{})
}

// FlateFactory creates Flate decoders.
type FlateFactory struct{}

// CreateDecoder creates a new Flate decoder.
func (f *FlateFactory) CreateDecoder() (Decoder, error) {
	return &FlateDecoder{}, nil
}

// FlateDecoder implements Flate/zlib decompression with pooled readers and bomb protection.
type FlateDecoder struct {
	decodeSizeHint       int
	exactDecodeSizeHint  int
	maxDecompressedBytes int64
}

// SetDecodeSizeHint sets a soft minimum buffer size hint for decoding.
func (d *FlateDecoder) SetDecodeSizeHint(size int) {
	d.decodeSizeHint = size
}

// SetExactDecodeSizeHint sets an exact buffer size hint for decoding.
func (d *FlateDecoder) SetExactDecodeSizeHint(size int) {
	d.exactDecodeSizeHint = size
}

// SetMaxDecompressedBytes overrides the maximum allowed decompressed output size.
func (d *FlateDecoder) SetMaxDecompressedBytes(limit int64) {
	d.maxDecompressedBytes = limit
}

func (d *FlateDecoder) effectiveMaxBytes() int64 {
	if d.maxDecompressedBytes > 0 {
		return d.maxDecompressedBytes
	}
	return defaultMaxDecompressedBytes
}

// initialDecodeBufferSize returns the initial buffer size for decoding.
// Honors explicit exact/soft hints (including tiny hints), and keeps a 1024-byte
// minimum floor when no hint is provided.
func (d *FlateDecoder) initialDecodeBufferSize(softMin int) int {
	if d.exactDecodeSizeHint > 0 {
		return d.exactDecodeSizeHint
	}
	if d.decodeSizeHint > 0 {
		if d.decodeSizeHint > softMin {
			return d.decodeSizeHint
		}
		return softMin
	}
	if softMin < defaultFlateMinBufferSize {
		return defaultFlateMinBufferSize
	}
	return softMin
}

func acquireZlibReader(r io.Reader) (io.ReadCloser, error) {
	if cached := zlibReaderPool.Get(); cached != nil {
		zr := cached.(io.ReadCloser)
		if resetter, ok := zr.(zlib.Resetter); ok {
			if err := resetter.Reset(r, nil); err == nil {
				return zr, nil
			}
			// Failed reset (e.g., invalid zlib header): return reader to pool and surface error.
			zlibReaderPool.Put(zr)
			return nil, zlib.ErrHeader
		}
	}
	return zlib.NewReader(r)
}

func releaseZlibReader(zr io.ReadCloser) {
	if zr == nil {
		return
	}
	zlibReaderPool.Put(zr)
}

func acquireFlateReader(r io.Reader) io.ReadCloser {
	if cached := flateReaderPool.Get(); cached != nil {
		fr := cached.(io.ReadCloser)
		if resetter, ok := fr.(flate.Resetter); ok {
			if err := resetter.Reset(r, nil); err == nil {
				return fr
			}
		}
	}
	return flate.NewReader(r)
}

func releaseFlateReader(fr io.ReadCloser) {
	if fr == nil {
		return
	}
	flateReaderPool.Put(fr)
}

func (d *FlateDecoder) readAllBounded(r io.Reader, softMin int) ([]byte, error) {
	limit := d.effectiveMaxBytes()
	initCap := d.initialDecodeBufferSize(softMin)
	if initCap > maxFlateInitialGrowBytes {
		initCap = maxFlateInitialGrowBytes
	}
	if int64(initCap) > limit {
		initCap = int(limit)
	}
	var buf bytes.Buffer
	if initCap > 0 {
		buf.Grow(initCap)
	}
	n, err := io.Copy(&buf, io.LimitReader(r, limit+1))
	if n > limit {
		return nil, ErrDecompressedSizeExceeded
	}
	if err != nil {
		// Upstream Poppler FlateStream::fill_buffer (FlateStream.cc:124-131) uses
		// inflate(..., Z_SYNC_FLUSH) and accepts all decompressed output even when
		// the stream ends after a sync-flush marker (00 00 ff ff) without Z_FINISH
		// or trailing Adler-32 checksum (common in Acrobat incremental XRef streams).
		if errors.Is(err, io.ErrUnexpectedEOF) && buf.Len() > 0 {
			return buf.Bytes(), nil
		}
		return nil, err
	}
	return buf.Bytes(), nil
}

// Decode decodes Flate-compressed data.
func (d *FlateDecoder) Decode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}

	softMin := len(data) * 3
	if softMin < len(data) {
		softMin = maxFlateInitialGrowBytes
	}

	// PDF FlateDecode commonly uses zlib-wrapped streams.
	if zr, err := acquireZlibReader(bytes.NewReader(data)); err == nil {
		out, copyErr := d.readAllBounded(zr, softMin)
		closeErr := zr.Close()
		releaseZlibReader(zr)
		if copyErr == nil {
			if closeErr != nil && !(errors.Is(closeErr, io.ErrUnexpectedEOF) && len(out) > 0) {
				return nil, closeErr
			}
			return out, nil
		}
		if errors.Is(copyErr, ErrDecompressedSizeExceeded) {
			return nil, copyErr
		}
	}

	// Fallback for raw DEFLATE streams.
	fr := acquireFlateReader(bytes.NewReader(data))
	out, copyErr := d.readAllBounded(fr, softMin)
	closeErr := fr.Close()
	releaseFlateReader(fr)
	if copyErr != nil {
		return nil, copyErr
	}
	if closeErr != nil && !(errors.Is(closeErr, io.ErrUnexpectedEOF) && len(out) > 0) {
		return nil, closeErr
	}
	return out, nil
}
