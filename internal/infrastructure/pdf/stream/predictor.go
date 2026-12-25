// Package stream provides PDF stream handling and filtering.
package stream

import (
	"errors"
	"fmt"

	"github.com/dh-kam/pdf-go/internal/domain/entity"
)

var (
	// ErrInvalidPredictor indicates an unsupported predictor type.
	ErrInvalidPredictor = errors.New("invalid predictor type")
	// ErrInvalidParameters indicates invalid predictor parameters.
	ErrInvalidParameters = errors.New("invalid predictor parameters")
	// ErrInvalidDataSize indicates the data size doesn't match expected dimensions.
	ErrInvalidDataSize = errors.New("invalid data size for given parameters")
)

// Predictor represents a predictor decoder interface.
type Predictor interface {
	// Decode decodes predictor-encoded data.
	Decode(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error)
}

type inPlacePredictor interface {
	DecodeInPlace(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error)
}

// DecodeParams represents predictor decode parameters from DecodeParms dictionary.
type DecodeParams struct {
	Predictor        int // Predictor type (1, 2, 10-15)
	Columns          int // Number of samples per row
	Colors           int // Number of color components per sample (default 1)
	BitsPerComponent int // Bits per component (default 8)
}

// GetDecodeParams extracts decode parameters from a dictionary.
// If params is nil, returns default values.
// If params is a dictionary, extracts Predictor, Columns, Colors, and BitsPerComponent.
func GetDecodeParams(params *entity.Dict) (*DecodeParams, error) {
	dp := &DecodeParams{
		Predictor:        1, // No prediction
		Columns:          1, // Default per PDF spec
		Colors:           1, // Default per PDF spec
		BitsPerComponent: 8, // Default per PDF spec
	}

	if params == nil {
		return dp, nil
	}

	// Extract Predictor
	if val := params.Get(streamNamePredictor); val != nil {
		if integer, ok := val.(*entity.Integer); ok {
			dp.Predictor = int(integer.Value())
		}
	}

	// Extract Columns
	if val := params.Get(streamNameColumns); val != nil {
		if integer, ok := val.(*entity.Integer); ok {
			dp.Columns = int(integer.Value())
		}
	}

	// Extract Colors
	if val := params.Get(streamNameColors); val != nil {
		if integer, ok := val.(*entity.Integer); ok {
			dp.Colors = int(integer.Value())
		}
	}

	// Extract BitsPerComponent
	if val := params.Get(streamNameBitsPerComponent); val != nil {
		if integer, ok := val.(*entity.Integer); ok {
			dp.BitsPerComponent = int(integer.Value())
		}
	}

	// Validate parameters
	if dp.Columns <= 0 {
		return nil, fmt.Errorf("%w: columns must be positive", ErrInvalidParameters)
	}
	if dp.Colors <= 0 {
		return nil, fmt.Errorf("%w: colors must be positive", ErrInvalidParameters)
	}
	if dp.BitsPerComponent <= 0 || dp.BitsPerComponent > 16 {
		return nil, fmt.Errorf("%w: bitsPerComponent must be 1-16", ErrInvalidParameters)
	}

	return dp, nil
}

// GetPredictor returns a predictor decoder for the given type.
func GetPredictor(predictorType int) (Predictor, error) {
	switch predictorType {
	case 1:
		return &NoPredictor{}, nil
	case 2:
		return &TIFFPredictor{}, nil
	case 10, 11, 12, 13, 14, 15:
		// PDF PNG predictors store a filter byte at the start of every row.
		return &PNGPredictor{predictorType: predictorType}, nil
	default:
		return nil, fmt.Errorf("%w: %d", ErrInvalidPredictor, predictorType)
	}
}

// NoPredictor implements predictor 1 (no prediction).
type NoPredictor struct{}

// Decode returns the data unchanged for predictor 1.
func (p *NoPredictor) Decode(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error) {
	// Predictor 1 is "no prediction" - pass through unchanged
	result := make([]byte, len(data))
	copy(result, data)
	return result, nil
}

// TIFFPredictor implements predictor 2 (TIFF predictor 2 - horizontal differencing).
type TIFFPredictor struct{}

// Decode decodes TIFF predictor 2 (horizontal differencing) encoded data.
// TIFF predictor works on a byte-per-sample basis, regardless of bitsPerComponent.
// It assumes each component is stored as a full byte (8 bits).
func (p *TIFFPredictor) Decode(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	result := make([]byte, len(data))
	copy(result, data)
	return p.DecodeInPlace(result, columns, colors, bitsPerComponent)
}

// DecodeInPlace decodes TIFF predictor 2 in the provided buffer.
func (p *TIFFPredictor) DecodeInPlace(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error) {
	// TIFF predictor works on bytes, so we need to calculate bytes per row
	// For TIFF predictor, each sample is assumed to be a full byte
	if columns <= 0 || colors <= 0 || int64(columns) > int64(defaultMaxDecompressedBytes)/int64(colors) {
		return nil, fmt.Errorf("%w: invalid TIFF predictor row dimensions (%d x %d)", ErrInvalidParameters, columns, colors)
	}
	bytesPerRow := columns * colors
	if bytesPerRow <= 0 {
		return nil, fmt.Errorf("%w: bytes per row must be positive", ErrInvalidParameters)
	}

	if len(data)%bytesPerRow != 0 {
		return nil, fmt.Errorf("%w: data length %d is not a multiple of row size %d",
			ErrInvalidDataSize, len(data), bytesPerRow)
	}

	// Apply horizontal differencing reversal (ISO 32000-1 §7.4.4.4):
	// each component sample is predicted from the same component of the previous pixel.
	rows := len(data) / bytesPerRow
	for row := 0; row < rows; row++ {
		rowOffset := row * bytesPerRow
		for col := colors; col < bytesPerRow; col++ {
			data[rowOffset+col] += data[rowOffset+col-colors]
		}
	}

	return data, nil
}

// PNGPredictor implements PNG prediction (predictors 10-15).
type PNGPredictor struct {
	predictorType int
}

// Decode decodes PNG predictor encoded data.
// PDF PNG prediction stores a filter byte per row followed by the filtered data.
func (p *PNGPredictor) Decode(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}
	owned := make([]byte, len(data))
	copy(owned, data)
	return p.DecodeInPlace(owned, columns, colors, bitsPerComponent)
}

// DecodeInPlace decodes PNG predictor rows in the provided buffer.
func (p *PNGPredictor) DecodeInPlace(data []byte, columns int, colors int, bitsPerComponent int) ([]byte, error) {
	// PDF PNG predictors use the PNG "bytes per pixel" distance for
	// Sub/Average/Paeth left references, while rows remain bit-packed.
	if columns <= 0 || colors <= 0 || bitsPerComponent <= 0 || bitsPerComponent > 16 || colors > 64 {
		return nil, fmt.Errorf("%w: invalid PNG predictor dimensions", ErrInvalidParameters)
	}
	bitsPerPixel := int64(colors) * int64(bitsPerComponent)
	if int64(columns) > (int64(defaultMaxDecompressedBytes)*8-7)/bitsPerPixel {
		return nil, fmt.Errorf("%w: PNG predictor row size overflow", ErrInvalidParameters)
	}
	bytesPerPixel := int((bitsPerPixel + 7) / 8)
	bytesPerRow := int((int64(columns)*bitsPerPixel + 7) / 8)

	if bytesPerRow <= 0 || bytesPerPixel <= 0 {
		return nil, fmt.Errorf("%w: bytes per row is zero", ErrInvalidParameters)
	}

	totalRowSize := bytesPerRow + 1 // +1 for the PNG filter byte
	if totalRowSize <= 1 {
		return nil, fmt.Errorf("%w: invalid PNG total row size", ErrInvalidParameters)
	}

	if len(data)%totalRowSize != 0 {
		return nil, fmt.Errorf("%w: data length %d is not a multiple of row size %d",
			ErrInvalidDataSize, len(data), totalRowSize)
	}

	rows := len(data) / totalRowSize
	resultLen := rows * bytesPerRow

	for row := 0; row < rows; row++ {
		rowOffset := row * totalRowSize
		var rowData []byte
		resultOffset := row * bytesPerRow
		var prevRow []byte
		if row > 0 {
			prevRow = data[resultOffset-bytesPerRow : resultOffset]
		}

		filterByte := data[rowOffset]
		rowData = data[rowOffset+1 : rowOffset+1+bytesPerRow]
		result := data[resultOffset : resultOffset+bytesPerRow]
		algorithm := int(filterByte)

		var err error
		switch algorithm {
		case 0: // None
			err = p.decodeNone(rowData, result)
		case 1: // Sub
			err = p.decodeSub(rowData, result, bytesPerPixel)
		case 2: // Up
			err = p.decodeUp(rowData, result, prevRow)
		case 3: // Average
			err = p.decodeAverage(rowData, result, bytesPerPixel, prevRow)
		case 4: // Paeth
			err = p.decodePaeth(rowData, result, bytesPerPixel, prevRow)
		default:
			return nil, fmt.Errorf("%w: unknown PNG filter type %d", ErrInvalidPredictor, algorithm)
		}

		if err != nil {
			return nil, err
		}
	}

	return data[:resultLen], nil
}

// decodeNone implements PNG None filter (filter type 0).
func (p *PNGPredictor) decodeNone(rowData, result []byte) error {
	copy(result, rowData)
	return nil
}

// decodeSub implements PNG Sub filter (filter type 1).
// Sub(x) = Raw(x) + Raw(x - bytesPerPixel)
func (p *PNGPredictor) decodeSub(rowData, result []byte, bytesPerPixel int) error {
	bytesPerRow := len(rowData)
	if len(result) != bytesPerRow {
		return fmt.Errorf("%w: row size mismatch", ErrInvalidDataSize)
	}

	for i := 0; i < bytesPerRow; i++ {
		if i < bytesPerPixel {
			result[i] = rowData[i]
		} else {
			result[i] = rowData[i] + result[i-bytesPerPixel]
		}
	}
	return nil
}

// decodeUp implements PNG Up filter (filter type 2).
// Up(x) = Raw(x) + Prior(x)
// where Prior(x) is the corresponding byte from the previous row.
func (p *PNGPredictor) decodeUp(rowData, result, prevRow []byte) error {
	bytesPerRow := len(rowData)
	if len(result) != bytesPerRow {
		return fmt.Errorf("%w: row size mismatch", ErrInvalidDataSize)
	}

	if len(prevRow) == 0 {
		// First row - no previous row, treat as None
		copy(result, rowData)
	} else {
		for i := 0; i < bytesPerRow; i++ {
			result[i] = rowData[i] + prevRow[i]
		}
	}
	return nil
}

// decodeAverage implements PNG Average filter (filter type 3).
// Average(x) = Raw(x) + floor((Raw(x - bytesPerPixel) + Prior(x)) / 2)
func (p *PNGPredictor) decodeAverage(rowData, result []byte, bytesPerPixel int, prevRow []byte) error {
	bytesPerRow := len(rowData)
	if len(result) != bytesPerRow {
		return fmt.Errorf("%w: row size mismatch", ErrInvalidDataSize)
	}

	for i := 0; i < bytesPerRow; i++ {
		var left byte
		if i >= bytesPerPixel {
			left = result[i-bytesPerPixel]
		}

		var up byte
		if len(prevRow) > 0 {
			up = prevRow[i]
		}

		avg := (int(left) + int(up)) / 2
		result[i] = rowData[i] + byte(avg)
	}
	return nil
}

// decodePaeth implements PNG Paeth filter (filter type 4).
// Paeth(x) = Raw(x) + PaethPredictor(Raw(x - bytesPerPixel), Prior(x), Prior(x - bytesPerPixel))
func (p *PNGPredictor) decodePaeth(rowData, result []byte, bytesPerPixel int, prevRow []byte) error {
	bytesPerRow := len(rowData)
	if len(result) != bytesPerRow {
		return fmt.Errorf("%w: row size mismatch", ErrInvalidDataSize)
	}

	for i := 0; i < bytesPerRow; i++ {
		var left byte
		if i >= bytesPerPixel {
			left = result[i-bytesPerPixel]
		}

		var up byte
		var upLeft byte
		if len(prevRow) > 0 {
			up = prevRow[i]
			if i >= bytesPerPixel {
				upLeft = prevRow[i-bytesPerPixel]
			}
		}

		predictor := paeth(left, up, upLeft)
		result[i] = rowData[i] + predictor
	}
	return nil
}

// paeth implements the Paeth predictor function from PNG specification.
func paeth(a, b, c byte) byte {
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

// ApplyPredictor applies the predictor to decoded data.
// This is a convenience function that extracts decode params and applies the predictor.
func ApplyPredictor(data []byte, params *entity.Dict) ([]byte, error) {
	decodeParams, err := GetDecodeParams(params)
	if err != nil {
		return nil, err
	}

	if decodeParams.Predictor == 1 {
		// No prediction - return data as-is
		return data, nil
	}

	predictor, err := GetPredictor(decodeParams.Predictor)
	if err != nil {
		return nil, err
	}

	return predictor.Decode(data, decodeParams.Columns, decodeParams.Colors, decodeParams.BitsPerComponent)
}

// ApplyPredictorInPlace applies the predictor to a caller-owned decoded buffer.
func ApplyPredictorInPlace(data []byte, params *entity.Dict) ([]byte, error) {
	decodeParams, err := GetDecodeParams(params)
	if err != nil {
		return nil, err
	}

	if decodeParams.Predictor == 1 {
		return data, nil
	}

	predictor, err := GetPredictor(decodeParams.Predictor)
	if err != nil {
		return nil, err
	}
	if inPlace, ok := predictor.(inPlacePredictor); ok {
		return inPlace.DecodeInPlace(data, decodeParams.Columns, decodeParams.Colors, decodeParams.BitsPerComponent)
	}
	return predictor.Decode(data, decodeParams.Columns, decodeParams.Colors, decodeParams.BitsPerComponent)
}

// ApplyPredictorWithParams applies the predictor with explicit decode parameters.
func ApplyPredictorWithParams(data []byte, params *DecodeParams) ([]byte, error) {
	if params.Predictor == 1 {
		// No prediction - return data as-is
		return data, nil
	}

	predictor, err := GetPredictor(params.Predictor)
	if err != nil {
		return nil, err
	}

	return predictor.Decode(data, params.Columns, params.Colors, params.BitsPerComponent)
}

// EncodeWithTIFFPredictor applies TIFF predictor 2 encoding (horizontal differencing).
// This is provided for completeness - typically only decoding is needed for PDF reading.
func EncodeWithTIFFPredictor(data []byte, columns int, colors int) []byte {
	if len(data) == 0 || columns <= 0 || colors <= 0 {
		return data
	}

	bytesPerRow := columns * colors
	if bytesPerRow <= 0 {
		return data
	}
	result := make([]byte, len(data))

	rows := len(data) / bytesPerRow
	for row := 0; row < rows; row++ {
		rowOffset := row * bytesPerRow
		// First pixel's component samples stay unchanged.
		copy(result[rowOffset:rowOffset+colors], data[rowOffset:rowOffset+colors])
		// Subsequent component samples store the difference from the previous pixel's matching component.
		for col := colors; col < bytesPerRow; col++ {
			result[rowOffset+col] = data[rowOffset+col] - data[rowOffset+col-colors]
		}
	}

	return result
}

// EncodeWithPNGPredictor applies PNG prediction encoding.
// This is provided for completeness - typically only decoding is needed for PDF reading.
func EncodeWithPNGPredictor(data []byte, columns int, colors int, bitsPerComponent int, algorithm int) ([]byte, error) {
	if len(data) == 0 {
		return data, nil
	}

	if algorithm < 0 || algorithm > 4 {
		return nil, fmt.Errorf("%w: invalid PNG filter algorithm %d", ErrInvalidPredictor, algorithm)
	}
	if columns <= 0 || colors <= 0 || bitsPerComponent <= 0 || bitsPerComponent > 16 || colors > 64 {
		return nil, fmt.Errorf("%w: invalid PNG predictor dimensions", ErrInvalidParameters)
	}

	bitsPerPixel := int64(colors) * int64(bitsPerComponent)
	bytesPerPixel := int((bitsPerPixel + 7) / 8)
	bytesPerRow := int((int64(columns)*bitsPerPixel + 7) / 8)

	if bytesPerRow <= 0 || len(data)%bytesPerRow != 0 {
		return nil, fmt.Errorf("%w: data length %d is not a multiple of row size %d",
			ErrInvalidDataSize, len(data), bytesPerRow)
	}

	rows := len(data) / bytesPerRow
	result := make([]byte, rows*(bytesPerRow+1))

	prevRow := make([]byte, bytesPerRow)

	for row := 0; row < rows; row++ {
		rowData := data[row*bytesPerRow : (row+1)*bytesPerRow]
		rowOffset := row * (bytesPerRow + 1)
		filterOffset := rowOffset
		dataOffset := rowOffset + 1

		result[filterOffset] = byte(algorithm)

		switch algorithm {
		case 0: // None
			copy(result[dataOffset:], rowData)
		case 1: // Sub
			for i := 0; i < bytesPerRow; i++ {
				if i < bytesPerPixel {
					result[dataOffset+i] = rowData[i]
				} else {
					result[dataOffset+i] = rowData[i] - rowData[i-bytesPerPixel]
				}
			}
		case 2: // Up
			for i := 0; i < bytesPerRow; i++ {
				result[dataOffset+i] = rowData[i] - prevRow[i]
			}
		case 3: // Average
			for i := 0; i < bytesPerRow; i++ {
				var left byte
				if i >= bytesPerPixel {
					left = rowData[i-bytesPerPixel]
				}
				avg := (int(left) + int(prevRow[i])) / 2
				result[dataOffset+i] = rowData[i] - byte(avg)
			}
		case 4: // Paeth
			for i := 0; i < bytesPerRow; i++ {
				var left byte
				if i >= bytesPerPixel {
					left = rowData[i-bytesPerPixel]
				}
				var upLeft byte
				if i >= bytesPerPixel {
					upLeft = prevRow[i-bytesPerPixel]
				}
				predictor := paeth(left, prevRow[i], upLeft)
				result[dataOffset+i] = rowData[i] - predictor
			}
		}

		// Update prevRow for next iteration
		copy(prevRow, rowData)
	}

	return result, nil
}

// CreateDecodeParams creates a DecodeParams dictionary from the given parameters.
func CreateDecodeParams(predictor, columns, colors, bitsPerComponent int) *entity.Dict {
	dict := entity.NewDict()
	dict.Set(entity.Name("Predictor"), entity.NewInteger(int64(predictor)))
	dict.Set(entity.Name("Columns"), entity.NewInteger(int64(columns)))
	dict.Set(entity.Name("Colors"), entity.NewInteger(int64(colors)))
	dict.Set(entity.Name("BitsPerComponent"), entity.NewInteger(int64(bitsPerComponent)))
	return dict
}
