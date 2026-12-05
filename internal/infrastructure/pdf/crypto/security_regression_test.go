package crypto

import (
	"bytes"
	"crypto/aes"
	"errors"
	"testing"
)

type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("simulated entropy exhaustion")
}

func TestEncryptStreamRandomIVDoesNotLeakLeadingPlaintext(t *testing.T) {
	key := bytes.Repeat([]byte{0x42}, 32)
	plaintext := []byte("CONFIDENTIAL_HDR_0123456789_SECRET_BODY_PAYLOAD")

	ct1, err := EncryptStreamRandomIV(key, plaintext, AlgorithmAES256Rev)
	if err != nil {
		t.Fatalf("EncryptStreamRandomIV failed: %v", err)
	}
	ct2, err := EncryptStreamRandomIV(key, plaintext, AlgorithmAES256Rev)
	if err != nil {
		t.Fatalf("second EncryptStreamRandomIV failed: %v", err)
	}

	if len(ct1) < aes.BlockSize {
		t.Fatalf("ciphertext too short: %d", len(ct1))
	}
	if bytes.Equal(ct1[:aes.BlockSize], plaintext[:aes.BlockSize]) {
		t.Fatalf("leading 16 plaintext bytes leaked as IV prefix")
	}
	if bytes.Equal(ct1[:aes.BlockSize], ct2[:aes.BlockSize]) {
		t.Fatalf("consecutive encryptions reused identical IV")
	}

	dec := DecryptStream(key, ct1, AlgorithmAES256Rev)
	if !bytes.Equal(dec, plaintext) {
		t.Fatalf("round-trip mismatch: got %q, want %q", dec, plaintext)
	}
}

func TestEncryptStreamRandomIVRefusesECBDowngradeOnRNGFailure(t *testing.T) {
	key := bytes.Repeat([]byte{0x24}, 32)
	plaintext := []byte("short secret")

	orig := randReader
	randReader = failingReader{}
	defer func() { randReader = orig }()

	if out, err := EncryptStreamRandomIV(key, plaintext, AlgorithmAES256Rev); err == nil || out != nil {
		t.Fatalf("expected error on RNG failure without ECB fallback, got out=%x err=%v", out, err)
	}

	// Legacy helper must also refuse silent ECB fallback on short payloads.
	if out := EncryptStream(key, plaintext, AlgorithmAES256Rev); out != nil {
		t.Fatalf("expected nil on RNG failure instead of ECB ciphertext, got %x", out)
	}
}
