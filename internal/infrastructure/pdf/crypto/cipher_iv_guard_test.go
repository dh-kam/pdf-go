package crypto

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestAESCipherInvalidIVDoesNotPanic(t *testing.T) {
	key := make([]byte, 16)
	c := NewAESCipher(key)
	payload := []byte("0123456789abcdef")

	for _, badIV := range [][]byte{nil, {}, {1, 2, 3}, make([]byte, 32)} {
		assert.NotPanics(t, func() {
			assert.Equal(t, payload, c.EncryptCBC(payload, badIV))
			assert.Equal(t, payload, c.DecryptCBC(payload, badIV))
			assert.Equal(t, payload, c.EncryptCTR(payload, badIV))
		})
	}
}
