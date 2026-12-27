package xref

import (
	"bytes"
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	pdfstream "github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// extractStreamDataFromDict extracts stream data from a stream dictionary.
// objectOffset is the offset where the object is located (for position-based extraction)
func (x *Table) extractStreamDataFromDict(streamDict *entity.Dict, objectOffset uint64) ([]byte, error) {
	return x.extractStreamDataFromDictAfter(streamDict, objectOffset, 0)
}

// extractStreamDataFromDictAfter extracts stream data when the caller knows the byte offset
// immediately following the parsed stream dictionary (dictEndOffset > objectOffset). This avoids
// scanning multi-megabyte binary streams with Rabin-Karp for "endstream".
func (x *Table) extractStreamDataFromDictAfter(streamDict *entity.Dict, objectOffset, dictEndOffset uint64) ([]byte, error) {
	length, err := x.resolveStreamLength(streamDict)
	if err != nil {
		return nil, err
	}

	if length < 0 || int(length) > len(x.stream) {
		return nil, fmt.Errorf("invalid stream length: %d", length)
	}

	streamPos := -1
	if dictEndOffset > objectOffset && int(dictEndOffset) < len(x.stream) {
		pos := skipPDFWhitespaceAndComments(x.stream, int(dictEndOffset))
		if pos+len("stream") <= len(x.stream) && bytes.HasPrefix(x.stream[pos:], []byte("stream")) {
			afterPos := pos + len("stream")
			if afterPos < len(x.stream) && isWhitespaceByte(x.stream[afterPos]) {
				streamPos = pos
			}
		} else if bytes.HasPrefix(x.stream[pos:], []byte("endobj")) {
			return nil, fmt.Errorf("object at offset %d is not a stream", objectOffset)
		} else {
			// Bounded fallback window for malformed whitespace/garbage between ">>" and "stream".
			winEnd := pos + 128
			if winEnd > len(x.stream) {
				winEnd = len(x.stream)
			}
			streamPos = findStreamKeywordOffset(x.stream, pos, winEnd)
		}
	}

	if streamPos < 0 {
		// Fallback for callers without dictEndOffset or non-standard spacing.
		searchStart := int(objectOffset)
		searchEnd := len(x.stream)
		if endStreamPos := bytes.Index(x.stream[searchStart:], []byte("endstream")); endStreamPos != -1 {
			searchEnd = searchStart + endStreamPos
		} else if endObjPos := bytes.Index(x.stream[searchStart:], []byte("endobj")); endObjPos != -1 {
			searchEnd = searchStart + endObjPos
		}

		streamPos = findStreamKeywordOffset(x.stream, searchStart, searchEnd)
		if streamPos < 0 {
			return nil, fmt.Errorf("could not find 'stream' keyword after offset %d", objectOffset)
		}
	}

	streamPos = skipStreamKeywordEOL(x.stream, streamPos+len("stream"))

	// Check if we have enough data
	if streamPos+int(length) > len(x.stream) {
		return nil, fmt.Errorf("stream data exceeds file bounds")
	}

	// Extract the stream data
	return x.stream[streamPos : streamPos+int(length)], nil
}

func skipPDFWhitespaceAndComments(data []byte, pos int) int {
	for pos < len(data) {
		b := data[pos]
		if isWhitespaceByte(b) {
			pos++
			continue
		}
		if b == '%' {
			pos++
			for pos < len(data) && data[pos] != '\n' && data[pos] != '\r' {
				pos++
			}
			continue
		}
		break
	}
	return pos
}

func skipStreamKeywordEOL(data []byte, pos int) int {
	if pos >= len(data) {
		return pos
	}
	if data[pos] == '\r' {
		pos++
		if pos < len(data) && data[pos] == '\n' {
			pos++
		}
		return pos
	}
	if data[pos] == '\n' {
		return pos + 1
	}
	return pos
}

func findStreamKeywordOffset(data []byte, start, end int) int {
	if start < 0 {
		start = 0
	}
	if end > len(data) {
		end = len(data)
	}
	if start >= end {
		return -1
	}

	searchAt := start
	for searchAt < end {
		relative := bytes.Index(data[searchAt:end], []byte("stream"))
		if relative < 0 {
			return -1
		}

		pos := searchAt + relative
		// "stream" may directly follow ">>" (compact PDFs write `>>stream\r\n`)
		// or a whitespace character. Reject only if preceded by a non-separator
		// character that would make this a false keyword (e.g. "downstream").
		prevByte := byte(0)
		if pos > 0 {
			prevByte = data[pos-1]
		}
		beforeOK := pos == 0 || isWhitespaceByte(prevByte) || prevByte == '>'
		afterPos := pos + len("stream")
		afterOK := afterPos < len(data) && isWhitespaceByte(data[afterPos])
		if beforeOK && afterOK {
			return pos
		}
		searchAt = pos + len("stream")
	}

	return -1
}

func (x *Table) resolveStreamLength(streamDict *entity.Dict) (int64, error) {
	if streamDict == nil {
		return 0, fmt.Errorf("stream missing /Length")
	}

	lengthVal := streamDict.Get(entity.Name("/Length"))
	if lengthVal == nil {
		return 0, fmt.Errorf("stream missing /Length")
	}

	switch v := lengthVal.(type) {
	case *entity.Integer:
		return v.Value(), nil
	case *entity.Real:
		return int64(v.Value()), nil
	case entity.Ref:
		resolved, err := x.Fetch(v)
		if err != nil {
			return 0, fmt.Errorf("resolve /Length ref %d %d R: %w", v.Num(), v.Gen(), err)
		}
		switch resolvedValue := resolved.(type) {
		case *entity.Integer:
			return resolvedValue.Value(), nil
		case *entity.Real:
			return int64(resolvedValue.Value()), nil
		default:
			return 0, fmt.Errorf("invalid resolved /Length type: %T", resolved)
		}
	default:
		return 0, fmt.Errorf("invalid /Length type: %T", lengthVal)
	}
}

// isWhitespaceByte checks if a byte is a PDF whitespace character.
func isWhitespaceByte(b byte) bool {
	return b == 0x00 || b == 0x09 || b == 0x0A || b == 0x0C || b == 0x0D || b == 0x20
}

// stringToBytes converts a PDF String to bytes.
func stringToBytes(str *entity.String) []byte {
	if str == nil {
		return nil
	}
	// For encrypted PDFs, the ID value is often hex encoded
	value := str.Value()
	if len(value) > 0 && value[0] == '<' {
		// Hex string
		hexStr := value[1 : len(value)-1]
		result := make([]byte, len(hexStr)/2)
		for i := 0; i < len(hexStr); i += 2 {
			if i+1 < len(hexStr) {
				var b byte
				switch {
				case hexStr[i] >= '0' && hexStr[i] <= '9':
					b = (hexStr[i] - '0') << 4
				case hexStr[i] >= 'a' && hexStr[i] <= 'f':
					b = (hexStr[i] - 'a' + 10) << 4
				case hexStr[i] >= 'A' && hexStr[i] <= 'F':
					b = (hexStr[i] - 'A' + 10) << 4
				}
				switch {
				case hexStr[i+1] >= '0' && hexStr[i+1] <= '9':
					b |= hexStr[i+1] - '0'
				case hexStr[i+1] >= 'a' && hexStr[i+1] <= 'f':
					b |= hexStr[i+1] - 'a' + 10
				case hexStr[i+1] >= 'A' && hexStr[i+1] <= 'F':
					b |= hexStr[i+1] - 'A' + 10
				}
				result[i/2] = b
			}
		}
		return result
	}
	// Regular string - convert to bytes
	return []byte(value)
}

// GetStreamData extracts decoded stream data from a stream dictionary reference.
// Returns the decoded bytes or an error if the stream cannot be extracted.
func (x *Table) GetStreamData(ref entity.Ref) ([]byte, error) {
	// Fetch the object
	obj, err := x.Fetch(ref)
	if err != nil {
		return nil, fmt.Errorf("fetch object: %w", err)
	}

	switch typed := obj.(type) {
	case *entity.Stream:
		decodedData, err := x.decodeStreamData(typed.Dict(), typed.RawBytes())
		if err != nil {
			return typed.RawBytes(), nil
		}
		return decodedData, nil
	case *entity.Dict:
		streamDict := typed

		// Get the entry to find the offset
		entry, ok := x.getEntry(int(ref.Num()))
		if !ok {
			return nil, fmt.Errorf("object not in xref table")
		}
		if entry.Free {
			return nil, fmt.Errorf("object is free")
		}

		// Extract raw stream data
		rawData, err := x.extractStreamDataFromDict(streamDict, entry.Offset)
		if err != nil {
			return nil, fmt.Errorf("extract stream data: %w", err)
		}

		// Decrypt if necessary
		if enc := x.encryptionForRef(ref); enc != nil {
			decrypted, err := enc.DecryptStream(rawData, ref.Num(), ref.Gen())
			if err == nil {
				rawData = decrypted
			}
		}

		// Decode filters
		decodedData, err := x.decodeStreamData(streamDict, rawData)
		if err != nil {
			// If decoding fails, return raw data
			return rawData, nil
		}
		return decodedData, nil
	default:
		return nil, fmt.Errorf("object is not a stream: %T", obj)
	}
}

// decodeStreamData decodes stream data using the filters specified in the dict.
func (x *Table) decodeStreamData(streamDict *entity.Dict, rawData []byte) ([]byte, error) {
	if streamDict == nil {
		return rawData, nil
	}

	streamObj := entity.NewStream(streamDict, rawData)
	return pdfstream.NewFromEntity(streamObj).Decode()
}
