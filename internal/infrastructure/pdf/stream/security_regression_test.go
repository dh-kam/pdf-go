package stream

import (
	"bytes"
	"compress/zlib"
	"errors"
	"io"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestFlateDecoderRejectsDecompressionBomb(t *testing.T) {
	// Compress 256KB of zeros (compresses to ~300 bytes) and set a strict 32KB cap.
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, err := zw.Write(make([]byte, 256*1024))
	require.NoError(t, err)
	require.NoError(t, zw.Close())

	dec := &FlateDecoder{}
	dec.SetMaxDecompressedBytes(32 * 1024)

	_, err = dec.Decode(compressed.Bytes())
	require.True(t, errors.Is(err, ErrDecompressedSizeExceeded), "expected ErrDecompressedSizeExceeded, got %v", err)
}

func TestFlateDecoderPooledReuseIsIsolated(t *testing.T) {
	payloads := [][]byte{
		[]byte("first pdf content stream payload 0123456789"),
		[]byte("second completely different payload ABCDEFG"),
		[]byte("third short"),
	}
	dec := &FlateDecoder{}
	for _, want := range payloads {
		var compressed bytes.Buffer
		zw := zlib.NewWriter(&compressed)
		_, err := zw.Write(want)
		require.NoError(t, err)
		require.NoError(t, zw.Close())

		got, err := dec.Decode(compressed.Bytes())
		require.NoError(t, err)
		require.Equal(t, want, got)
	}
}

func BenchmarkFlateDecoderOptimizedVsNaive(b *testing.B) {
	raw := bytes.Repeat([]byte("BT /F1 12 Tf 72 720 Td (Hello PDF-Go Stream Benchmark) Tj ET\n"), 200)
	var compressed bytes.Buffer
	zw := zlib.NewWriter(&compressed)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	payload := compressed.Bytes()

	b.Run("FlateDecoderWithPoolAndHint", func(b *testing.B) {
		dec := &FlateDecoder{}
		dec.SetExactDecodeSizeHint(len(raw))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			out, err := dec.Decode(payload)
			if err != nil || len(out) != len(raw) {
				b.Fatalf("decode failed: len=%d err=%v", len(out), err)
			}
		}
	})

	b.Run("NaiveZlibNewReaderNoHint", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			zr, err := zlib.NewReader(bytes.NewReader(payload))
			if err != nil {
				b.Fatal(err)
			}
			var buf bytes.Buffer
			_, err = io.Copy(&buf, zr)
			_ = zr.Close()
			if err != nil || buf.Len() != len(raw) {
				b.Fatal(err)
			}
		}
	})
}
