package stream

func init() {
	RegisterDecoder(FilterASCIIHex, &ASCIIHexFactory{})
}

// ASCIIHexFactory creates ASCIIHex decoders.
type ASCIIHexFactory struct{}

// CreateDecoder creates a new ASCIIHex decoder.
func (f *ASCIIHexFactory) CreateDecoder() (Decoder, error) {
	return &ASCIIHexDecoder{}, nil
}

// ASCIIHexDecoder implements ASCIIHex decoding.
type ASCIIHexDecoder struct{}

// Decode decodes ASCIIHex-encoded data in a single pass.
func (d *ASCIIHexDecoder) Decode(data []byte) ([]byte, error) {
	result := make([]byte, 0, (len(data)+1)/2)
	hasFirst := false
	var firstByte byte

	for _, c := range data {
		if isASCIIWhitespace(c) || c == '>' {
			continue
		}
		if !hasFirst {
			firstByte = c
			hasFirst = true
			continue
		}
		hasFirst = false
		high := decodeHexByte(firstByte)
		low := decodeHexByte(c)
		if high == 255 || low == 255 {
			// Invalid hex digit, skip pair.
			continue
		}
		result = append(result, high<<4|low)
	}

	// Pad trailing odd nibble with '0'.
	if hasFirst {
		if high := decodeHexByte(firstByte); high != 255 {
			result = append(result, high<<4)
		}
	}

	return result, nil
}

// decodeHexByte decodes a single hex byte.
// Returns 255 for invalid digits.
func decodeHexByte(c byte) byte {
	switch {
	case c >= '0' && c <= '9':
		return c - '0'
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10
	default:
		return 255 // Invalid
	}
}
