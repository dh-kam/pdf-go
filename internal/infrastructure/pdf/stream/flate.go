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
	defaultFlateMinBufferSize   = 1024
	maxFlateInitialGrowBytes    = 16 << 20  // Cap initial Grow hint at 16MB to prevent hint-spoofing OOM
	defaultMaxDecompressedBytes = 256 << 20 // 256MB hard cap against decompression bombs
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

	// Direct []byte read avoids bytes.Buffer.ReadFrom's MinRead(512) 2x overshoot
	// right before EOF when exactDecodeSizeHint matches the decompressed payload.
	if d.exactDecodeSizeHint > 0 && initCap > 0 && d.exactDecodeSizeHint == initCap {
		out := make([]byte, initCap)
		n, err := io.ReadFull(r, out)
		if err == nil {
			var probe [1]byte
			pn, perr := r.Read(probe[:])
			if pn == 0 && (perr == io.EOF || errors.Is(perr, io.ErrUnexpectedEOF)) {
				return out, nil
			}
			if int64(n+pn) > limit {
				return nil, ErrDecompressedSizeExceeded
			}
			// Actual output exceeded exact hint: continue bounded growth.
			out = append(out, probe[:pn]...)
			if perr != nil {
				if perr == io.EOF || errors.Is(perr, io.ErrUnexpectedEOF) {
					return out, nil
				}
				return nil, perr
			}
			return readRemainingBounded(r, out, limit)
		}
		if err == io.EOF || errors.Is(err, io.ErrUnexpectedEOF) {
			if n > 0 || err == io.EOF {
				return out[:n], nil
			}
			return nil, err
		}
		return nil, err
	}

	if initCap < 512 {
		initCap = 512
	}
	if int64(initCap) > limit {
		initCap = int(limit)
	}
	return readRemainingBounded(r, make([]byte, 0, initCap), limit)
}

func readRemainingBounded(r io.Reader, out []byte, limit int64) ([]byte, error) {
	var probe [1]byte
	for {
		if len(out) == cap(out) {
			// Probe 1 byte before doubling capacity so exact-fit buffers never 2x grow at EOF.
			pn, perr := r.Read(probe[:])
			if pn > 0 {
				if int64(len(out)+pn) > limit {
					return nil, ErrDecompressedSizeExceeded
				}
				newCap := cap(out) * 2
				if newCap < len(out)+512 {
					newCap = len(out) + 512
				}
				if int64(newCap) > limit {
					newCap = int(limit)
				}
				if newCap < len(out)+pn {
					newCap = len(out) + pn
				}
				grown := make([]byte, len(out)+pn, newCap)
				copy(grown, out)
				copy(grown[len(out):], probe[:pn])
				out = grown
			}
			if perr != nil {
				if perr == io.EOF {
					return out, nil
				}
				if errors.Is(perr, io.ErrUnexpectedEOF) && len(out) > 0 {
					return out, nil
				}
				return nil, perr
			}
			continue
		}

		readEnd := cap(out)
		if int64(readEnd) > limit {
			readEnd = int(limit)
		}
		n, err := r.Read(out[len(out):readEnd])
		out = out[:len(out)+n]
		if err != nil {
			if err == io.EOF {
				return out, nil
			}
			// Upstream Poppler FlateStream::fill_buffer (FlateStream.cc:124-131) uses
			// inflate(..., Z_SYNC_FLUSH) and accepts all decompressed output even when
			// the stream ends after a sync-flush marker (00 00 ff ff) without Z_FINISH
			// or trailing Adler-32 checksum (common in Acrobat incremental XRef streams).
			if errors.Is(err, io.ErrUnexpectedEOF) && len(out) > 0 {
				return out, nil
			}
			return nil, err
		}
	}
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
