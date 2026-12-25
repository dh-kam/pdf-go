package stream

func init() {
	RegisterDecoder(FilterRunLength, &RunLengthFactory{})
}

// RunLengthFactory creates RunLength decoders.
type RunLengthFactory struct{}

// CreateDecoder creates a new RunLength decoder.
func (f *RunLengthFactory) CreateDecoder() (Decoder, error) {
	return &RunLengthDecoder{}, nil
}

// RunLengthDecoder implements RunLength decoding.
type RunLengthDecoder struct{}

// Decode decodes RunLength-encoded data.
func (d *RunLengthDecoder) Decode(data []byte) ([]byte, error) {
	if len(data) == 0 {
		return nil, nil
	}
	initCap := len(data)
	if initCap > maxFlateInitialGrowBytes {
		initCap = maxFlateInitialGrowBytes
	}
	result := make([]byte, 0, initCap)
	pos := 0

	for pos < len(data) {
		b := data[pos]
		pos++

		switch {
		case b < 128:
			// Literal run: copy next n+1 bytes
			runLen := int(b) + 1
			if pos+runLen > len(data) {
				runLen = len(data) - pos
			}
			if int64(len(result)+runLen) > defaultMaxDecompressedBytes {
				return nil, ErrDecompressedSizeExceeded
			}
			result = append(result, data[pos:pos+runLen]...)
			pos += runLen
		case b > 128:
			// Repeat run: repeat next byte (257-b) times
			runLen := 257 - int(b)
			if pos >= len(data) {
				break
			}
			if int64(len(result)+runLen) > defaultMaxDecompressedBytes {
				return nil, ErrDecompressedSizeExceeded
			}
			repeatByte := data[pos]
			pos++
			start := len(result)
			result = result[:start]
			for len(result)+runLen > cap(result) {
				result = append(result, repeatByte)
				runLen--
			}
			if runLen > 0 {
				fillStart := len(result)
				result = result[:fillStart+runLen]
				for i := fillStart; i < len(result); i++ {
					result[i] = repeatByte
				}
			}
		default:
			// b == 128 is EOD (End of Data) - stop processing
			return result, nil
		}
	}

	return result, nil
}
