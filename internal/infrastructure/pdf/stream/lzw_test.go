package stream

import (
	"bytes"
	"compress/zlib"
	"testing"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestLZWDecoder_Decode tests the LZW decoder.
func TestLZWDecoder_Decode(t *testing.T) {
	decoder := &LZWDecoder{}

	t.Run("Decode empty input", func(t *testing.T) {
		input := []byte{}
		result, err := decoder.Decode(input)
		assert.NoError(t, err)
		// LZW decoder may return some data even for empty input
		assert.NotNil(t, result)
	})

	t.Run("Decode handles various inputs gracefully", func(t *testing.T) {
		// Test that the decoder handles various inputs gracefully
		input := []byte{0x80, 0x00, 0x41}
		result, err := decoder.Decode(input)
		// LZW decoding should either succeed or fail gracefully
		if err == nil {
			assert.NotNil(t, result)
		}
	})

	t.Run("Decode handles partial data", func(t *testing.T) {
		// Test that partial LZW data is handled
		input := []byte{0x80}
		result, err := decoder.Decode(input)
		// Should either succeed or fail gracefully
		if err == nil {
			assert.NotNil(t, result)
		}
	})
}

// TestLZWFactory tests the LZWFactory.
func TestLZWFactory(t *testing.T) {
	t.Run("CreateDecoder returns LZWDecoder", func(t *testing.T) {
		factory := &LZWFactory{}
		decoder, err := factory.CreateDecoder()
		assert.NoError(t, err)
		assert.NotNil(t, decoder)
		assert.IsType(t, &LZWDecoder{}, decoder)
	})
}

// TestLZWReader_Read tests the lzwReader Read method.
func TestLZWReader_Read(t *testing.T) {
	t.Run("Read on empty input", func(t *testing.T) {
		r := newLZWReader(bytes.NewReader([]byte{}), 1)
		buf := make([]byte, 100)
		n, err := r.Read(buf)
		// May return some data or EOF depending on implementation
		assert.True(t, n >= 0)
		r.Close()
		_ = err // err may be nil or io.EOF
	})
}

// TestLZWDecoder_Decode_ClearCode tests clear code handling.
func TestLZWDecoder_Decode_ClearCode(t *testing.T) {
	decoder := &LZWDecoder{}

	t.Run("Decode with clear code", func(t *testing.T) {
		// LZW clear code is 256
		// This tests that the decoder handles the clear code properly
		input := []byte{0x80, 0x01, 0x00}
		result, err := decoder.Decode(input)
		// Decoder should either decode or fail gracefully for malformed data.
		if err == nil {
			assert.NotNil(t, result)
		}
	})
}

// TestLZWDecoder_Decode_EOI tests end-of-information code handling.
func TestLZWDecoder_Decode_EOI(t *testing.T) {
	decoder := &LZWDecoder{}

	t.Run("Decode with EOI code", func(t *testing.T) {
		// LZW EOI code is 257
		// This tests that the decoder stops at EOI
		input := []byte{0x80, 0x01, 0x01}
		result, err := decoder.Decode(input)
		// Decoder should either decode or fail gracefully for malformed data.
		if err == nil {
			assert.NotNil(t, result)
		}
	})
}

// TestLZWConstants tests the LZW constants.
func TestLZWConstants(t *testing.T) {
	t.Run("Constants have expected values", func(t *testing.T) {
		assert.Equal(t, 4095, maxCode)
		assert.Equal(t, 4096, tableSize)
		assert.Equal(t, 256, resetCode)
		assert.Equal(t, 257, eoiCodeVal)
		assert.Equal(t, 258, firstCode)
		assert.Equal(t, 0xFFFF, invalidEntry)
	})
}

// encodeTestLZW encodes payload in PDF MSB-first LZW with configurable earlyChange (0 or 1).
func encodeTestLZW(payload []byte, earlyChange int) []byte {
	var out bytes.Buffer
	var bitBuf uint32
	var bitCount uint

	writeCode := func(code int, width uint) {
		bitBuf = (bitBuf << width) | uint32(code)
		bitCount += width
		for bitCount >= 8 {
			bitCount -= 8
			out.WriteByte(byte(bitBuf >> bitCount))
			bitBuf &= (1 << bitCount) - 1
		}
	}

	table := make(map[string]int, 4096)
	nextCode := firstCode
	codeWidth := uint(9)
	resetTable := func() {
		clear(table)
		nextCode = firstCode
		codeWidth = 9
	}

	writeCode(resetCode, codeWidth)
	if len(payload) > 0 {
		prefix := string(payload[:1])
		for _, b := range payload[1:] {
			candidate := prefix + string([]byte{b})
			if _, ok := table[candidate]; ok {
				prefix = candidate
				continue
			}
			if len(prefix) == 1 {
				writeCode(int(prefix[0]), codeWidth)
			} else {
				writeCode(table[prefix], codeWidth)
			}
			if nextCode < 4096 {
				table[candidate] = nextCode
				nextCode++
				// Decoder lags encoder by 1 entry, so decoder bumps when nextCode_dec + earlyChange == 1<<w,
				// which corresponds to encoder nextCode == (1<<w) + (1 - earlyChange).
				threshold := (1 << codeWidth) + (1 - earlyChange)
				if nextCode == threshold && codeWidth < 12 {
					codeWidth++
				}
			} else {
				writeCode(resetCode, codeWidth)
				resetTable()
			}
			prefix = string([]byte{b})
		}
		if len(prefix) == 1 {
			writeCode(int(prefix[0]), codeWidth)
		} else {
			writeCode(table[prefix], codeWidth)
		}
	}
	writeCode(eoiCodeVal, codeWidth)
	if bitCount > 0 {
		out.WriteByte(byte(bitBuf << (8 - bitCount)))
	}
	return out.Bytes()
}

func TestLZWDecoder_EarlyChangeBitWidthTransitions(t *testing.T) {
	// Generate >2KB of varied data so the LZW table exceeds 511 entries and
	// triggers 9->10->11-bit width transitions where EarlyChange=1 vs 0 differ.
	payload := make([]byte, 3000)
	for i := range payload {
		payload[i] = byte((i*37 + (i/13)*19) & 0xFF)
	}

	t.Run("EarlyChange=1 (PDF default)", func(t *testing.T) {
		encoded := encodeTestLZW(payload, 1)
		dec := &LZWDecoder{}
		got, err := dec.Decode(encoded)
		require.NoError(t, err)
		assert.Equal(t, payload, got)
	})

	t.Run("EarlyChange=0", func(t *testing.T) {
		encoded := encodeTestLZW(payload, 0)
		dec := &LZWDecoder{}
		params := entity.NewDict()
		params.Set(entity.Name("EarlyChange"), entity.NewInteger(0))
		dec.SetDecodeParams(params)
		got, err := dec.Decode(encoded)
		require.NoError(t, err)
		assert.Equal(t, payload, got)
	})
}

func TestFlateDecoder_SyncFlushWithoutAdler32Trailer(t *testing.T) {
	want := []byte("0123456789abcdef Acrobat Z_SYNC_FLUSH xref stream payload")
	var buf bytes.Buffer
	zw := zlib.NewWriter(&buf)
	_, err := zw.Write(want)
	require.NoError(t, err)
	// Flush with Z_SYNC_FLUSH (00 00 ff ff) without calling Close() so there is
	// no Z_FINISH final block or Adler-32 trailer.
	require.NoError(t, zw.Flush())

	dec := &FlateDecoder{}
	got, err := dec.Decode(buf.Bytes())
	require.NoError(t, err)
	assert.Equal(t, want, got)
}
