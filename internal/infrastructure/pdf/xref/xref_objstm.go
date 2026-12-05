package xref

import (
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
	"github.com/dh-kam/pdf-go/internal/infrastructure/pdf/parser"
	pdfstream "github.com/dh-kam/pdf-go/internal/infrastructure/pdf/stream"
)

// parseObjectStream parses an object from an object stream.
// streamNum is the object number of the object stream
// index is the index of the object within the stream (0-based)
// ref is the reference of the object being extracted
func (x *Table) parseObjectStream(streamNum uint32, index uint16, ref entity.Ref) (entity.Object, error) {
	// Get the offset of the object stream
	objNum := int(streamNum)
	if objNum >= len(x.entries) || x.entries[objNum] == nil {
		return nil, fmt.Errorf("object stream %d not found in XRef", streamNum)
	}

	// Fetch the object stream object
	streamRef := entity.NewRef(streamNum, 0)
	streamObj, err := x.Fetch(streamRef)
	if err != nil {
		return nil, fmt.Errorf("failed to fetch object stream %d: %w", streamNum, err)
	}

	var (
		streamDict  *entity.Dict
		decodedData []byte
	)

	switch v := streamObj.(type) {
	case *entity.Stream:
		streamDict = v.Dict()
		infraStream := pdfstream.NewFromEntity(v)
		decodedData, err = infraStream.Decode()
		if err != nil {
			return nil, fmt.Errorf("failed to decode object stream %d: %w", streamNum, err)
		}
	case *entity.Dict:
		// Backward-compatible fallback path if the object is still parsed as a plain dict.
		streamDict = v
		streamOffset := x.entries[objNum].Offset
		streamData, extractErr := x.extractStreamDataFromDict(streamDict, streamOffset)
		if extractErr != nil {
			return nil, fmt.Errorf("failed to extract object stream data: %w", extractErr)
		}
		decodedData, err = x.decodeStream(streamData, streamDict)
		if err != nil {
			return nil, fmt.Errorf("failed to decode object stream: %w", err)
		}
	default:
		return nil, fmt.Errorf("object stream %d has invalid type %T", streamNum, streamObj)
	}

	// Check if it's an object stream
	typeVal := streamDict.Get(entity.Name("/Type"))
	if typeVal != entity.Name("ObjStm") {
		return nil, fmt.Errorf("object %d is not an object stream (Type=%v)", streamNum, typeVal)
	}

	// Get /N (number of objects in the stream)
	nVal := streamDict.Get(entity.Name("/N"))
	if nVal == nil {
		return nil, fmt.Errorf("object stream missing /N")
	}
	n, ok := nVal.(*entity.Integer)
	if !ok {
		return nil, fmt.Errorf("invalid /N type: %T", nVal)
	}
	numObjects := int(n.Value())

	if int(index) >= numObjects {
		return nil, fmt.Errorf("object index %d out of range (0-%d)", index, numObjects-1)
	}

	// Get /First (offset to first object in stream data)
	firstVal := streamDict.Get(entity.Name("/First"))
	if firstVal == nil {
		return nil, fmt.Errorf("object stream missing /First")
	}
	first, ok := firstVal.(*entity.Integer)
	if !ok {
		return nil, fmt.Errorf("invalid /First type: %T", firstVal)
	}
	firstOffset := int(first.Value())

	// Parse the object offsets from the beginning of the stream
	// The first part contains: objNum0 offset0 objNum1 offset1 objNum2 offset2 ...
	// Where offsets are from the start of the object data (at position First)
	offsets := make([]int, numObjects)
	objNumbers := make([]int64, numObjects)

	// Parse using lexer for robustness
	lexer := parser.NewLexerBytes(decodedData[:firstOffset])

	// Read interleaved object numbers and offsets
	for i := 0; i < numObjects; i++ {
		// Read object number
		token, err := lexer.NextToken()
		if err != nil {
			return nil, fmt.Errorf("failed to read object number %d: %w", i, err)
		}
		if token.Type != parser.TokenNumber {
			return nil, fmt.Errorf("expected object number, got %s", token.Type)
		}
		objNum := parseInt64(token.Value)
		objNumbers[i] = objNum

		// Read offset
		token, err = lexer.NextToken()
		if err != nil {
			return nil, fmt.Errorf("failed to read offset %d: %w", i, err)
		}
		if token.Type != parser.TokenNumber {
			return nil, fmt.Errorf("expected offset, got %s", token.Type)
		}
		offset := parseInt64(token.Value)
		offsets[i] = int(offset)
	}

	// Find the object at the given index
	if int(index) >= len(offsets) {
		return nil, fmt.Errorf("object index %d out of range", index)
	}
	if objNumbers[int(index)] != int64(ref.Num()) {
		return nil, fmt.Errorf("object stream index %d contains object %d, expected %d", index, objNumbers[int(index)], ref.Num())
	}

	objStart := firstOffset + offsets[int(index)]
	var objEnd int
	if int(index)+1 < len(offsets) {
		objEnd = firstOffset + offsets[int(index)+1]
	} else {
		objEnd = len(decodedData)
	}

	// Extract and parse the object
	objData := decodedData[objStart:objEnd]

	// Parse the object
	objLexer := parser.NewLexerBytes(objData)
	objParser := parser.NewParser(objLexer, x)

	obj, err := objParser.ParseObject()
	if err != nil {
		return nil, err
	}

	// Decrypt the object if encryption is enabled
	if x.encryption != nil && x.encryption.IsAuthenticated() {
		obj = x.decryptObject(obj, ref)
	}

	return obj, nil
}
