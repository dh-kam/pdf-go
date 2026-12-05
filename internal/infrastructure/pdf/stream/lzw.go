package stream

import (
	"bytes"
	"fmt"
	"io"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

func init() {
	RegisterDecoder(FilterLZW, &LZWFactory{})
}

// LZWFactory creates LZW decoders.
type LZWFactory struct{}

// CreateDecoder creates a new LZW decoder.
func (f *LZWFactory) CreateDecoder() (Decoder, error) {
	return &LZWDecoder{earlyChange: 1, earlyChangeSet: true}, nil
}

// LZWDecoder implements PDF LZWDecode decompression following ISO 32000-1 §7.4.4.2
// and upstream Poppler LZWStream (poppler/Stream.cc:1498-1696).
type LZWDecoder struct {
	earlyChange    int // 1 is PDF default; 0 disables early code-width change.
	earlyChangeSet bool
}

// SetDecodeParams sets LZW-specific decode parameters.
func (d *LZWDecoder) SetDecodeParams(params *entity.Dict) {
	if params == nil {
		return
	}
	if value, ok := objectToInt(params.Get(entity.Name("EarlyChange"))); ok {
		if value == 0 {
			d.earlyChange = 0
		} else {
			d.earlyChange = 1
		}
		d.earlyChangeSet = true
	}
}

func (d *LZWDecoder) effectiveEarlyChange() int {
	if !d.earlyChangeSet {
		return 1 // ISO 32000-1 Table 8 default: EarlyChange = 1.
	}
	if d.earlyChange == 0 {
		return 0
	}
	return 1
}

type lzwTableEntry struct {
	length int
	head   int
	tail   byte
}

// Decode decodes LZW-compressed PDF stream data matching Poppler LZWStream::processNextCode.
func (d *LZWDecoder) Decode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}
	return decodeLZWPoppler(data, d.effectiveEarlyChange(), defaultMaxDecompressedBytes)
}

func decodeLZWPoppler(data []byte, early int, maxBytes int) ([]byte, error) {
	if len(data) == 0 {
		return []byte{}, nil
	}

	var table [4097]lzwTableEntry
	var seqBuf [4097]byte

	nextCode := firstCode
	nextBits := 9
	seqLength := 0
	first := true
	prevCode := 0
	var newChar byte

	var inputBuf uint32
	inputBits := 0
	pos := 0

	getCode := func() int {
		for inputBits < nextBits {
			if pos >= len(data) {
				return -1
			}
			inputBuf = (inputBuf << 8) | uint32(data[pos])
			pos++
			inputBits += 8
		}
		code := int((inputBuf >> (inputBits - nextBits)) & ((uint32(1) << nextBits) - 1))
		inputBits -= nextBits
		return code
	}

	clearTable := func() {
		nextCode = firstCode
		nextBits = 9
		seqLength = 0
		first = true
		newChar = 0
	}

	out := make([]byte, 0, min(len(data)*3, maxFlateInitialGrowBytes))

	for {
		code := getCode()
		if code < 0 || code == eoiCodeVal {
			break
		}
		if code == resetCode {
			clearTable()
			continue
		}

		nextLength := seqLength + 1
		if code < 256 {
			seqBuf[0] = byte(code)
			seqLength = 1
		} else if code < nextCode {
			seqLength = table[code].length
			if seqLength <= 0 || seqLength >= len(seqBuf) {
				return nil, fmt.Errorf("lzw decode failed: invalid sequence length %d", seqLength)
			}
			j := code
			for i := seqLength - 1; i > 0; i-- {
				seqBuf[i] = table[j].tail
				j = table[j].head
			}
			seqBuf[0] = byte(j)
		} else if code == nextCode {
			if first || seqLength >= len(seqBuf) {
				return nil, fmt.Errorf("lzw decode failed: invalid KwKwK code %d", code)
			}
			seqBuf[seqLength] = newChar
			seqLength++
		} else {
			// Poppler LZWStream::processNextCode logs an error and stops at EOF,
			// returning bytes decoded so far when partial output exists.
			if len(out) > 0 {
				break
			}
			return nil, fmt.Errorf("lzw decode failed: unexpected code %d (nextCode=%d)", code, nextCode)
		}

		if maxBytes > 0 && len(out)+seqLength > maxBytes {
			return nil, ErrDecompressedSizeExceeded
		}
		out = append(out, seqBuf[:seqLength]...)

		newChar = seqBuf[0]
		if first {
			first = false
		} else {
			if nextCode < 4097 {
				table[nextCode].length = nextLength
				table[nextCode].head = prevCode
				table[nextCode].tail = newChar
				nextCode++
			}
			switch nextCode + early {
			case 512:
				nextBits = 10
			case 1024:
				nextBits = 11
			case 2048:
				nextBits = 12
			}
		}
		prevCode = code
	}

	return out, nil
}

// lzwReader is kept as a thin adapter for existing tests.
type lzwReader struct {
	reader *bytes.Reader
}

const (
	maxCode      = 4095
	tableSize    = 4096
	resetCode    = 256
	eoiCodeVal   = 257
	firstCode    = 258
	invalidEntry = 0xFFFF
)

func newLZWReader(r io.Reader, earlyChange int) io.ReadCloser {
	raw, _ := io.ReadAll(io.LimitReader(r, int64(defaultMaxDecompressedBytes)+1))
	decoded, err := decodeLZWPoppler(raw, earlyChange, defaultMaxDecompressedBytes)
	if err != nil {
		return &lzwReader{reader: bytes.NewReader(nil)}
	}
	return &lzwReader{reader: bytes.NewReader(decoded)}
}

// Read is an exported API.
func (l *lzwReader) Read(p []byte) (int, error) {
	if l == nil || l.reader == nil {
		return 0, io.EOF
	}
	return l.reader.Read(p)
}

// Close is an exported API.
func (l *lzwReader) Close() error {
	return nil
}
