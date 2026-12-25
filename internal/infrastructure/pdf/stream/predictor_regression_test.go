package stream

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTIFFPredictor_MultiColorRGBRoundTrip(t *testing.T) {
	// 3 RGB pixels in 1 row: (10,20,30), (15,25,35), (25,30,45)
	original := []byte{
		10, 20, 30,
		15, 25, 35,
		25, 30, 45,
	}
	encoded := EncodeWithTIFFPredictor(original, 3, 3)
	// Per ISO 32000-1 §7.4.4.4: diffs are per color component across adjacent pixels.
	assert.Equal(t, []byte{
		10, 20, 30,
		5, 5, 5,
		10, 5, 10,
	}, encoded)

	decoded, err := (&TIFFPredictor{}).Decode(encoded, 3, 3, 8)
	require.NoError(t, err)
	assert.Equal(t, original, decoded)
}

func TestEncodeAndDecodePNGPredictor_MultiColorRGBRoundTrip(t *testing.T) {
	original := []byte{
		10, 20, 30, 40, 50, 60,
		15, 25, 35, 55, 65, 75,
	}

	predictor, err := GetPredictor(10)
	require.NoError(t, err)

	for alg := 0; alg <= 4; alg++ {
		t.Run(fmt.Sprintf("alg_%d", alg), func(t *testing.T) {
			encoded, err := EncodeWithPNGPredictor(original, 2, 3, 8, alg)
			require.NoError(t, err)
			decoded, err := predictor.Decode(encoded, 2, 3, 8)
			require.NoError(t, err)
			assert.Equal(t, original, decoded)
		})
	}
}
