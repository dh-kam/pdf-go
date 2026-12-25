package stream

func init() {
	RegisterDecoder(FilterASCII85, &ASCII85Factory{})
}

// ASCII85Factory creates ASCII85 decoders.
type ASCII85Factory struct{}

// CreateDecoder creates a new ASCII85 decoder.
func (f *ASCII85Factory) CreateDecoder() (Decoder, error) {
	return &ASCII85Decoder{}, nil
}

// ASCII85Decoder implements ASCII85 (Base85) decoding.
type ASCII85Decoder struct{}

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v'
}

// Decode decodes ASCII85-encoded data in a single pass with a decompression ceiling.
func (d *ASCII85Decoder) Decode(data []byte) ([]byte, error) {
	start := 0
	for start < len(data) && isASCIIWhitespace(data[start]) {
		start++
	}
	end := len(data)
	for end > start && isASCIIWhitespace(data[end-1]) {
		end--
	}
	if start >= end {
		return nil, nil
	}

	// Skip optional Adobe-style "<~" prefix (allowing whitespace between '<' and '~').
	if data[start] == '<' {
		next := start + 1
		for next < end && isASCIIWhitespace(data[next]) {
			next++
		}
		if next < end && data[next] == '~' {
			start = next + 1
		}
	}
	// Strip optional "~>" suffix (allowing whitespace between '~' and '>').
	if end > start && data[end-1] == '>' {
		prev := end - 2
		for prev >= start && isASCIIWhitespace(data[prev]) {
			prev--
		}
		if prev >= start && data[prev] == '~' {
			end = prev
		}
	}

	initCap := ((end - start) * 4) / 5
	if initCap > maxFlateInitialGrowBytes {
		initCap = maxFlateInitialGrowBytes
	}
	result := make([]byte, 0, initCap)
	tuple := uint32(0)
	count := 0

	for i := start; i < end; i++ {
		c := data[i]
		if isASCIIWhitespace(c) {
			continue
		}
		switch {
		case c == 'z':
			// 'z' is shorthand for a full zero tuple and is only valid between tuples.
			if count != 0 {
				continue
			}
			if int64(len(result)+4) > defaultMaxDecompressedBytes {
				return nil, ErrDecompressedSizeExceeded
			}
			result = append(result, 0, 0, 0, 0)
		case c < '!' || c > 'u':
			// Keep decoder permissive for malformed streams.
			continue
		default:
			tuple = tuple*85 + uint32(c-'!')
			count++
			if count == 5 {
				if int64(len(result)+4) > defaultMaxDecompressedBytes {
					return nil, ErrDecompressedSizeExceeded
				}
				result = append(result,
					byte(tuple>>24),
					byte(tuple>>16),
					byte(tuple>>8),
					byte(tuple),
				)
				tuple = 0
				count = 0
			}
		}
	}

	// Partial tuple: at least 2 chars are required for output.
	if count > 1 {
		if int64(len(result)+count-1) > defaultMaxDecompressedBytes {
			return nil, ErrDecompressedSizeExceeded
		}
		for i := count; i < 5; i++ {
			tuple = tuple*85 + 84 // 'u' padding
		}
		for i := 0; i < count-1; i++ {
			shift := uint(24 - 8*i)
			result = append(result, byte(tuple>>shift))
		}
	}

	return result, nil
}

// removeWhitespace removes ASCII whitespace from data.
func removeWhitespace(data []byte) []byte {
	result := make([]byte, 0, len(data))
	for _, c := range data {
		if !isASCIIWhitespace(c) {
			result = append(result, c)
		}
	}
	return result
}
