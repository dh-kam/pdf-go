// Package main: canonical PNG encoder.
//
// This file implements a libpng-compatible PNG encoder for RGB8 (no alpha) +
// IHDR + pHYs(150 DPI) + IDAT(zlib best-compression, "first-min sum" filter
// tie-break) + IEND. It exists so the splash backend's parity gate
// (test/integration/splash/parity_test.go — sha256 byte-equal) can match
// pdftoppm's output exactly. Stdlib image/png picks Paeth where libpng picks
// Sub when both produce the same sum-of-absolute-deltas, which would
// otherwise prevent byte-for-byte equality.
package main

import (
	"bufio"
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"hash/adler32"
	"hash/crc32"
	"image"
	"io"
	"sync"
)

const (
	pngStreamBufSize     = 64 << 10
	maxPooledPNGRowBytes = 128 << 10 // Cap pooled filter scratch rows at 128 KB
)

var (
	pngBufioWriterPool = sync.Pool{
		New: func() any { return bufio.NewWriterSize(io.Discard, pngStreamBufSize) },
	}
	pngZlibBestPool  sync.Pool
	pngZlibSpeedPool sync.Pool
	pngFilterBufPool sync.Pool
)

type pngFilterScratch struct {
	prev      []byte
	curr      []byte
	upZeroRow []byte
	cands     [5][]byte
}

func acquirePNGFilterScratch(rowLen int) *pngFilterScratch {
	var s *pngFilterScratch
	if v := pngFilterBufPool.Get(); v != nil {
		s = v.(*pngFilterScratch)
	} else {
		s = &pngFilterScratch{}
	}
	if cap(s.prev) < rowLen {
		s.prev = make([]byte, rowLen)
	} else {
		s.prev = s.prev[:rowLen]
		clear(s.prev)
	}
	if cap(s.curr) < rowLen {
		s.curr = make([]byte, rowLen)
	} else {
		s.curr = s.curr[:rowLen]
	}
	if cap(s.upZeroRow) < rowLen+1 {
		s.upZeroRow = make([]byte, rowLen+1)
		s.upZeroRow[0] = 2 // PNG filter type Up, all delta bytes zero
	} else {
		s.upZeroRow = s.upZeroRow[:rowLen+1]
		s.upZeroRow[0] = 2
	}
	for i := range s.cands {
		if cap(s.cands[i]) < rowLen+1 {
			s.cands[i] = make([]byte, rowLen+1)
		} else {
			s.cands[i] = s.cands[i][:rowLen+1]
		}
		s.cands[i][0] = byte(i)
	}
	return s
}

func releasePNGFilterScratch(s *pngFilterScratch) {
	if s == nil || cap(s.prev) > maxPooledPNGRowBytes {
		return
	}
	pngFilterBufPool.Put(s)
}

func acquireZlibWriter(w io.Writer, level int) (*zlib.Writer, error) {
	var pool *sync.Pool
	switch level {
	case zlib.BestCompression:
		pool = &pngZlibBestPool
	case zlib.BestSpeed:
		pool = &pngZlibSpeedPool
	}
	if pool != nil {
		if v := pool.Get(); v != nil {
			zw := v.(*zlib.Writer)
			zw.Reset(w)
			return zw, nil
		}
	}
	return zlib.NewWriterLevel(w, level)
}

func releaseZlibWriter(zw *zlib.Writer, level int) {
	if zw == nil {
		return
	}
	var pool *sync.Pool
	switch level {
	case zlib.BestCompression:
		pool = &pngZlibBestPool
	case zlib.BestSpeed:
		pool = &pngZlibSpeedPool
	default:
		return
	}
	zw.Reset(io.Discard)
	pool.Put(zw)
}

func encodePNGCanonicalWithCompression(w io.Writer, img image.Image, compressionLevel int) error {
	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	if err := writePNGCanonicalPrefix(w, width, height); err != nil {
		return err
	}
	return writePNGCanonicalIDATAndEnd(w, img, width, height, compressionLevel)
}

func encodePNGCanonicalRGB8WithCompression(w io.Writer, src rgb8ScanlineSource, compressionLevel int) error {
	bounds := src.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	if err := writePNGCanonicalPrefix(w, width, height); err != nil {
		return err
	}

	var idat []byte
	var err error
	if ws, ok := w.(writeSeeker); ok {
		if compressionLevel == zlib.BestCompression {
			err = writeIDATChunkStreamingFilteredRGB8(ws, src, width, height, compressionLevel)
		} else {
			err = writeIDATChunkStreamingRGB8(ws, src, width, height, compressionLevel)
		}
		if err != nil {
			return err
		}
		return writeChunk(w, "IEND", nil)
	}
	if compressionLevel == zlib.BestCompression {
		idat, err = zlibCompressFilteredRGB8Scanlines(src, width, height, compressionLevel)
	} else {
		idat, err = zlibCompressUnfilteredRGB8Scanlines(src, width, height, compressionLevel)
	}
	if err != nil {
		return err
	}
	if err := writeChunk(w, "IDAT", idat); err != nil {
		return err
	}
	return writeChunk(w, "IEND", nil)
}

type rgb8ScanlineSource interface {
	Bounds() image.Rectangle
	RGB8Scanline(y int, dst []byte) bool
}

func writePNGCanonicalPrefix(w io.Writer, width, height int) error {
	// PNG signature (libpng / RFC 2083 §3.1).
	if _, err := w.Write([]byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}); err != nil {
		return err
	}

	// IHDR — 13 bytes: width, height, depth=8, color=2 (truecolor), compression=0, filter=0, interlace=0.
	ihdr := make([]byte, 13)
	binary.BigEndian.PutUint32(ihdr[0:4], uint32(width))
	binary.BigEndian.PutUint32(ihdr[4:8], uint32(height))
	ihdr[8] = 8  // bit depth
	ihdr[9] = 2  // color type RGB
	ihdr[10] = 0 // compression
	ihdr[11] = 0 // filter
	ihdr[12] = 0 // interlace
	if err := writeChunk(w, "IHDR", ihdr); err != nil {
		return err
	}

	// pHYs — pdftoppm at 150 DPI emits 5905 px/m on both axes (0x00001711),
	// unit = 1 (meter). 150 DPI * 39.3700787... = 5905.5 → libpng rounds to 5905.
	phys := make([]byte, 9)
	binary.BigEndian.PutUint32(phys[0:4], 5905)
	binary.BigEndian.PutUint32(phys[4:8], 5905)
	phys[8] = 1 // unit: meter
	if err := writeChunk(w, "pHYs", phys); err != nil {
		return err
	}
	return nil
}

func writePNGCanonicalIDATAndEnd(w io.Writer, img image.Image, width, height int, compressionLevel int) error {
	// IDAT — filter rows libpng-style, then zlib-compress.
	//
	// Keep the default best-compression path byte-for-byte stable for the
	// Poppler/libpng parity gate. Fast/no-compression outputs are used for
	// profiling and comparison runs, so stream unfiltered rows directly into
	// zlib there. This avoids both the second full-page filtered-scanline
	// allocation and the five-filter libpng heuristic on every row.
	var idat []byte
	var err error
	if compressionLevel == zlib.BestCompression {
		if ws, ok := w.(writeSeeker); ok {
			if err := writeIDATChunkStreamingFiltered(ws, img, width, height, compressionLevel); err != nil {
				return err
			}
			return writeChunk(w, "IEND", nil)
		}
		idat, err = zlibCompressFilteredScanlines(img, width, height, compressionLevel)
	} else if ws, ok := w.(writeSeeker); ok {
		err = writeIDATChunkStreaming(ws, img, width, height, compressionLevel)
		if err != nil {
			return err
		}
		return writeChunk(w, "IEND", nil)
	} else {
		idat, err = zlibCompressUnfilteredScanlines(img, width, height, compressionLevel)
	}
	if err != nil {
		return err
	}
	if err := writeChunk(w, "IDAT", idat); err != nil {
		return err
	}

	// IEND.
	return writeChunk(w, "IEND", nil)
}

// writeChunk emits a PNG chunk: 4-byte length (data only) + 4-byte type + data + 4-byte CRC32 of (type+data).
func writeChunk(w io.Writer, ctype string, data []byte) error {
	if len(ctype) != 4 {
		return fmt.Errorf("chunk type %q must be 4 bytes", ctype)
	}
	var hdr [8]byte
	binary.BigEndian.PutUint32(hdr[0:4], uint32(len(data)))
	copy(hdr[4:8], ctype)
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	if len(data) > 0 {
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	sum := crc32.Update(0, crc32.IEEETable, hdr[4:8])
	if len(data) > 0 {
		sum = crc32.Update(sum, crc32.IEEETable, data)
	}
	var tail [4]byte
	binary.BigEndian.PutUint32(tail[:], sum)
	_, err := w.Write(tail[:])
	return err
}

func writeFilteredScanlines(w io.Writer, img image.Image, width, height int) error {
	bounds := img.Bounds()
	const bpp = 3
	rowLen := width * bpp
	prev := make([]byte, rowLen)
	curr := make([]byte, rowLen)

	// Each candidate buffer stores [filterByte | rowLen filtered bytes] so the
	// winning filter row can be written directly without an extra per-row copy.
	var cands [5][]byte
	for i := range cands {
		cands[i] = make([]byte, rowLen+1)
		cands[i][0] = byte(i)
	}

	for y := 0; y < height; y++ {
		// Load current row as RGB8.
		off := 0
		switch im := img.(type) {
		case *image.RGBA:
			srcOff := im.PixOffset(bounds.Min.X, bounds.Min.Y+y)
			for x := 0; x < width; x++ {
				curr[off+0] = im.Pix[srcOff]
				curr[off+1] = im.Pix[srcOff+1]
				curr[off+2] = im.Pix[srcOff+2]
				off += bpp
				srcOff += 4
			}
		case *image.Gray:
			srcOff := im.PixOffset(bounds.Min.X, bounds.Min.Y+y)
			for x := 0; x < width; x++ {
				g := im.Pix[srcOff]
				curr[off+0] = g
				curr[off+1] = g
				curr[off+2] = g
				off += bpp
				srcOff++
			}
		default:
			for x := 0; x < width; x++ {
				r, g, b, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
				curr[off+0] = uint8(r >> 8)
				curr[off+1] = uint8(g >> 8)
				curr[off+2] = uint8(b >> 8)
				off += bpp
			}
		}

		// Pick filter with minimum sum-of-signed-bytes-as-unsigned
		// (libpng's heuristic), preserving FIRST-MIN tie break with early abort.
		bestF := 0
		bestSum := filterRowAndAbsSum(0, curr, prev, bpp, cands[0][1:], 1<<62)
		for f := 1; f < 5; f++ {
			s := filterRowAndAbsSum(f, curr, prev, bpp, cands[f][1:], bestSum)
			if s < bestSum {
				bestSum = s
				bestF = f
			}
		}
		if _, err := w.Write(cands[bestF]); err != nil {
			return err
		}

		// Swap prev/curr.
		prev, curr = curr, prev
	}
	return nil
}

func writeFilteredRGB8Scanlines(w io.Writer, src rgb8ScanlineSource, width, height int) error {
	bounds := src.Bounds()
	const bpp = 3
	rowLen := width * bpp
	scratch := acquirePNGFilterScratch(rowLen)
	defer releasePNGFilterScratch(scratch)
	prev := scratch.prev
	curr := scratch.curr
	cands := &scratch.cands

	for y := 0; y < height; y++ {
		if !src.RGB8Scanline(bounds.Min.Y+y, curr) {
			return fmt.Errorf("read RGB8 scanline %d", bounds.Min.Y+y)
		}

		// Identical non-black consecutive row fast path:
		// If curr == prev and the first pixel is non-zero, filters 0 (None) and
		// 1 (Sub) both have sum >= 1 while filter 2 (Up) produces all-zero deltas
		// (sum == 0), which cannot be beaten under strict '<' tie-breaking.
		if rowLen >= bpp && (curr[0]|curr[1]|curr[2]) != 0 && bytes.Equal(curr, prev) {
			if _, err := w.Write(scratch.upZeroRow); err != nil {
				return err
			}
			prev, curr = curr, prev
			continue
		}

		bestF := 0
		bestSum := filterRowAndAbsSum(0, curr, prev, bpp, cands[0][1:], 1<<62)
		if bestSum > 0 {
			for f := 1; f < 5; f++ {
				s := filterRowAndAbsSum(f, curr, prev, bpp, cands[f][1:], bestSum)
				if s < bestSum {
					bestSum = s
					bestF = f
					if bestSum == 0 {
						break
					}
				}
			}
		}
		if _, err := w.Write(cands[bestF]); err != nil {
			return err
		}

		prev, curr = curr, prev
	}
	return nil
}

func writeUnfilteredScanlines(w io.Writer, img image.Image, width, height int) error {
	bounds := img.Bounds()
	const bpp = 3
	rowLen := width * bpp
	out := make([]byte, rowLen+1)
	out[0] = 0

	for y := 0; y < height; y++ {
		off := 1
		switch im := img.(type) {
		case *image.RGBA:
			srcOff := im.PixOffset(bounds.Min.X, bounds.Min.Y+y)
			for x := 0; x < width; x++ {
				out[off+0] = im.Pix[srcOff]
				out[off+1] = im.Pix[srcOff+1]
				out[off+2] = im.Pix[srcOff+2]
				off += bpp
				srcOff += 4
			}
		case *image.Gray:
			srcOff := im.PixOffset(bounds.Min.X, bounds.Min.Y+y)
			for x := 0; x < width; x++ {
				g := im.Pix[srcOff]
				out[off+0] = g
				out[off+1] = g
				out[off+2] = g
				off += bpp
				srcOff++
			}
		default:
			for x := 0; x < width; x++ {
				r, g, b, _ := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
				out[off+0] = uint8(r >> 8)
				out[off+1] = uint8(g >> 8)
				out[off+2] = uint8(b >> 8)
				off += bpp
			}
		}
		if _, err := w.Write(out); err != nil {
			return err
		}
	}
	return nil
}

func writeUnfilteredRGB8Scanlines(w io.Writer, src rgb8ScanlineSource, width, height int) error {
	bounds := src.Bounds()
	rowLen := width * 3
	scratch := acquirePNGFilterScratch(rowLen)
	defer releasePNGFilterScratch(scratch)
	out := scratch.cands[0]
	out[0] = 0
	for y := 0; y < height; y++ {
		if !src.RGB8Scanline(bounds.Min.Y+y, out[1:]) {
			return fmt.Errorf("read RGB8 scanline %d", bounds.Min.Y+y)
		}
		if _, err := w.Write(out); err != nil {
			return err
		}
	}
	return nil
}

var absSignedByteLUT = func() [256]int64 {
	var lut [256]int64
	for i := 0; i < 256; i++ {
		v := int8(i)
		if v < 0 {
			lut[i] = int64(-int(v))
		} else {
			lut[i] = int64(v)
		}
	}
	return lut
}()

// filterRowAndAbsSum applies PNG filter ftype into dst while accumulating
// libpng's sum of signed absolute byte deltas. Because every term is >= 0 and
// libpng uses strict '<' (FIRST-MIN tie-break), filters f >= 1 can abort early
// as soon as sum >= limit without changing the chosen filter or output bytes.
func filterRowAndAbsSum(ftype int, curr, prev []byte, bpp int, dst []byte, limit int64) int64 {
	rowLen := len(curr)
	if rowLen == 0 {
		return 0
	}
	var sum int64
	prefix := bpp
	if prefix > rowLen {
		prefix = rowLen
	}
	switch ftype {
	case 0: // None
		for i := 0; i < rowLen; i++ {
			v := curr[i]
			dst[i] = v
			sum += absSignedByteLUT[v]
		}
	case 1: // Sub: f(x) = curr[x] - curr[x-bpp]
		for i := 0; i < prefix; i++ {
			v := curr[i]
			dst[i] = v
			sum += absSignedByteLUT[v]
		}
		for i := prefix; i < rowLen; i++ {
			v := curr[i] - curr[i-bpp]
			dst[i] = v
			sum += absSignedByteLUT[v]
			if sum >= limit {
				return sum
			}
		}
	case 2: // Up: f(x) = curr[x] - prev[x]
		for i := 0; i < rowLen; i++ {
			v := curr[i] - prev[i]
			dst[i] = v
			sum += absSignedByteLUT[v]
			if sum >= limit {
				return sum
			}
		}
	case 3: // Average: f(x) = curr[x] - floor((left + up)/2)
		for i := 0; i < prefix; i++ {
			v := curr[i] - (prev[i] >> 1)
			dst[i] = v
			sum += absSignedByteLUT[v]
		}
		for i := prefix; i < rowLen; i++ {
			avg := (uint16(curr[i-bpp]) + uint16(prev[i])) >> 1
			v := curr[i] - byte(avg)
			dst[i] = v
			sum += absSignedByteLUT[v]
			if sum >= limit {
				return sum
			}
		}
	case 4: // Paeth
		for i := 0; i < prefix; i++ {
			v := curr[i] - paethPredictor(0, prev[i], 0)
			dst[i] = v
			sum += absSignedByteLUT[v]
		}
		for i := prefix; i < rowLen; i++ {
			v := curr[i] - paethPredictor(curr[i-bpp], prev[i], prev[i-bpp])
			dst[i] = v
			sum += absSignedByteLUT[v]
			if sum >= limit {
				return sum
			}
		}
	}
	return sum
}

// paethPredictor implements PNG spec §9.4.
func paethPredictor(a, b, c byte) byte {
	p := int(a) + int(b) - int(c)
	pa := abs(p - int(a))
	pb := abs(p - int(b))
	pc := abs(p - int(c))
	switch {
	case pa <= pb && pa <= pc:
		return a
	case pb <= pc:
		return b
	default:
		return c
	}
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

func zlibCompressFilteredScanlines(img image.Image, width, height int, level int) ([]byte, error) {
	var buf bytesBufferRef
	zw, err := zlib.NewWriterLevel(&buf, level)
	if err != nil {
		return nil, err
	}
	if err := writeFilteredScanlines(zw, img, width, height); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.b, nil
}

// zlibCompressUnfilteredScanlines streams filter-0 PNG rows into zlib without
// first materializing the full image payload. This path is intentionally only
// used for fast/no-compression output, not for byte-stable best compression.
func zlibCompressUnfilteredScanlines(img image.Image, width, height int, level int) ([]byte, error) {
	buf := bytesBufferRef{b: make([]byte, 0, initialIDATCapacity(width, height, level))}
	zw, err := zlib.NewWriterLevel(&buf, level)
	if err != nil {
		return nil, err
	}
	if err := writeUnfilteredScanlines(zw, img, width, height); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.b, nil
}

func zlibCompressFilteredRGB8Scanlines(src rgb8ScanlineSource, width, height int, level int) ([]byte, error) {
	var buf bytesBufferRef
	zw, err := zlib.NewWriterLevel(&buf, level)
	if err != nil {
		return nil, err
	}
	if err := writeFilteredRGB8Scanlines(zw, src, width, height); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.b, nil
}

func zlibCompressUnfilteredRGB8Scanlines(src rgb8ScanlineSource, width, height int, level int) ([]byte, error) {
	buf := bytesBufferRef{b: make([]byte, 0, initialIDATCapacity(width, height, level))}
	zw, err := zlib.NewWriterLevel(&buf, level)
	if err != nil {
		return nil, err
	}
	if err := writeUnfilteredRGB8Scanlines(zw, src, width, height); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.b, nil
}

type writeSeeker interface {
	io.Writer
	io.Seeker
}

func writeIDATChunkStreaming(w writeSeeker, img image.Image, width, height int, level int) error {
	return writeIDATChunkStreamingWith(w, level, func(zw io.Writer) error {
		return writeUnfilteredScanlines(zw, img, width, height)
	})
}

func writeIDATChunkStreamingFiltered(w writeSeeker, img image.Image, width, height int, level int) error {
	return writeIDATChunkStreamingWith(w, level, func(zw io.Writer) error {
		return writeFilteredScanlines(zw, img, width, height)
	})
}

func writeIDATChunkStreamingRGB8(w writeSeeker, src rgb8ScanlineSource, width, height int, level int) error {
	return writeIDATChunkStreamingWith(w, level, func(zw io.Writer) error {
		return writeUnfilteredRGB8Scanlines(zw, src, width, height)
	})
}

func writeIDATChunkStreamingFilteredRGB8(w writeSeeker, src rgb8ScanlineSource, width, height int, level int) error {
	return writeIDATChunkStreamingWith(w, level, func(zw io.Writer) error {
		return writeFilteredRGB8Scanlines(zw, src, width, height)
	})
}

func writeIDATChunkStreamingWith(w writeSeeker, level int, writePayload func(io.Writer) error) error {
	start, err := w.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}

	// Buffer writes inside the streaming IDAT path while keeping w as the
	// underlying io.WriteSeeker. Always Flush() before Seek() to patch length.
	bw := pngBufioWriterPool.Get().(*bufio.Writer)
	bw.Reset(w)
	defer func() {
		bw.Reset(io.Discard)
		pngBufioWriterPool.Put(bw)
	}()

	var hdr [8]byte
	copy(hdr[4:8], "IDAT")
	if _, err := bw.Write(hdr[:]); err != nil {
		return err
	}

	crc := crc32.NewIEEE()
	_, _ = crc.Write([]byte("IDAT"))
	cw := &idatChunkDataWriter{w: bw, crc: crc}
	if level == zlib.NoCompression {
		zw := newZlibStoredWriter(cw)
		if err := writePayload(zw); err != nil {
			_ = zw.Close()
			return err
		}
		if err := zw.Close(); err != nil {
			return err
		}
	} else {
		zw, err := acquireZlibWriter(cw, level)
		if err != nil {
			return err
		}
		if err := writePayload(zw); err != nil {
			_ = zw.Close()
			releaseZlibWriter(zw, level)
			return err
		}
		closeErr := zw.Close()
		releaseZlibWriter(zw, level)
		if closeErr != nil {
			return closeErr
		}
	}

	var tail [4]byte
	binary.BigEndian.PutUint32(tail[:], crc.Sum32())
	if _, err := bw.Write(tail[:]); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
		return err
	}

	end, err := w.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	const maxPNGChunkLen = int64(1<<32 - 1)
	if cw.n > maxPNGChunkLen {
		return fmt.Errorf("IDAT chunk too large: %d bytes", cw.n)
	}
	binary.BigEndian.PutUint32(hdr[0:4], uint32(cw.n))
	if _, err := w.Seek(start, io.SeekStart); err != nil {
		return err
	}
	if _, err := w.Write(hdr[:]); err != nil {
		return err
	}
	_, err = w.Seek(end, io.SeekStart)
	return err
}

type idatChunkDataWriter struct {
	w   io.Writer
	crc interface {
		Write([]byte) (int, error)
		Sum32() uint32
	}
	n int64
}

func (w *idatChunkDataWriter) Write(p []byte) (int, error) {
	n, err := w.w.Write(p)
	if n > 0 {
		_, _ = w.crc.Write(p[:n])
		w.n += int64(n)
	}
	return n, err
}

const maxStoredDeflateBlock = 65535

type zlibStoredWriter struct {
	w     io.Writer
	adler interface {
		Write([]byte) (int, error)
		Sum32() uint32
	}
	pending []byte
	started bool
	closed  bool
}

func newZlibStoredWriter(w io.Writer) *zlibStoredWriter {
	return &zlibStoredWriter{
		w:       w,
		adler:   adler32.New(),
		pending: make([]byte, 0, maxStoredDeflateBlock),
	}
}

func (w *zlibStoredWriter) Write(p []byte) (int, error) {
	if w.closed {
		return 0, fmt.Errorf("zlib stored writer is closed")
	}
	total := len(p)
	if len(p) > 0 {
		_, _ = w.adler.Write(p)
	}
	for len(p) > 0 {
		n := maxStoredDeflateBlock - len(w.pending)
		if n > len(p) {
			n = len(p)
		}
		w.pending = append(w.pending, p[:n]...)
		p = p[n:]
		if len(w.pending) == maxStoredDeflateBlock {
			if err := w.ensureStarted(); err != nil {
				return total - len(p), err
			}
			if err := w.writeBlock(false, w.pending); err != nil {
				return total - len(p), err
			}
			w.pending = w.pending[:0]
		}
	}
	return total, nil
}

func (w *zlibStoredWriter) Close() error {
	if w.closed {
		return nil
	}
	w.closed = true
	if err := w.ensureStarted(); err != nil {
		return err
	}
	if err := w.writeBlock(true, w.pending); err != nil {
		return err
	}
	var checksum [4]byte
	binary.BigEndian.PutUint32(checksum[:], w.adler.Sum32())
	_, err := w.w.Write(checksum[:])
	return err
}

func (w *zlibStoredWriter) ensureStarted() error {
	if w.started {
		return nil
	}
	w.started = true
	_, err := w.w.Write([]byte{0x78, 0x01})
	return err
}

func (w *zlibStoredWriter) writeBlock(final bool, data []byte) error {
	if len(data) > maxStoredDeflateBlock {
		return fmt.Errorf("stored deflate block too large: %d", len(data))
	}
	var hdr [5]byte
	if final {
		hdr[0] = 0x01
	}
	binary.LittleEndian.PutUint16(hdr[1:3], uint16(len(data)))
	binary.LittleEndian.PutUint16(hdr[3:5], ^uint16(len(data)))
	if _, err := w.w.Write(hdr[:]); err != nil {
		return err
	}
	_, err := w.w.Write(data)
	return err
}

func initialIDATCapacity(width, height int, level int) int {
	if width <= 0 || height <= 0 {
		return 0
	}
	rawLen := height * (width*3 + 1)
	if rawLen <= 0 {
		return 0
	}
	if level == zlib.NoCompression {
		blocks := rawLen/65535 + 1
		return rawLen + blocks*5 + 16
	}
	if level == zlib.BestSpeed {
		capacity := rawLen / 8
		const minCapacity = 256 << 10
		const maxCapacity = 4 << 20
		if capacity < minCapacity {
			return minCapacity
		}
		if capacity > maxCapacity {
			return maxCapacity
		}
		return capacity
	}
	return 0
}

// bytesBufferRef is a tiny io.Writer that appends to an internal slice — used
// so we can avoid pulling bytes.Buffer into this file's import set (keeps the
// import list to {compress/zlib, encoding/binary, fmt, hash/crc32, image, io}).
type bytesBufferRef struct{ b []byte }

func (w *bytesBufferRef) Write(p []byte) (int, error) {
	w.b = append(w.b, p...)
	return len(p), nil
}
