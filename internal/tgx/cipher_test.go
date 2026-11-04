package tgx

import (
	"bytes"
	"testing"
)

func TestCipherRoundtrip(t *testing.T) {
	c, err := NewCipher("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatalf("NewCipher() error: %v", err)
	}

	tests := []struct {
		name      string
		plaintext string
	}{
		{name: "telegram token", plaintext: "7216548321:AAF-3gxNr8weLoww_example_token_value"},
		{name: "empty", plaintext: ""},
		{name: "unicode", plaintext: "токен-бота-🔒"},
		{name: "large", plaintext: string(bytes.Repeat([]byte("a"), 64*1024))},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ct, err := c.Encrypt([]byte(tt.plaintext))
			if err != nil {
				t.Fatalf("Encrypt() error: %v", err)
			}
			if bytes.Contains(ct, []byte(tt.plaintext)) && tt.plaintext != "" {
				t.Fatal("ciphertext leaks plaintext")
			}
			got, err := c.Decrypt(ct)
			if err != nil {
				t.Fatalf("Decrypt() error: %v", err)
			}
			if string(got) != tt.plaintext {
				t.Fatalf("roundtrip mismatch: got %q, want %q", got, tt.plaintext)
			}
		})
	}
}

func TestCipherUniqueCiphertexts(t *testing.T) {
	c := mustCipher(t)
	pt := []byte("7216548321:AAF-token")

	ct1, err := c.Encrypt(pt)
	if err != nil {
		t.Fatalf("Encrypt() error: %v", err)
	}
	ct2, err := c.Encrypt(pt)
	if err != nil {
		t.Fatalf("Encrypt() error: %v", err)
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("two encryptions of the same plaintext must differ (nonce randomness)")
	}
}

func TestCipherTamperedCiphertext(t *testing.T) {
	c := mustCipher(t)
	ct, err := c.Encrypt([]byte("secret-token"))
	if err != nil {
		t.Fatalf("Encrypt() error: %v", err)
	}
	ct[len(ct)-1] ^= 0xFF
	if _, err := c.Decrypt(ct); err == nil {
		t.Fatal("Decrypt() must fail on tampered ciphertext")
	}
}

func TestCipherWrongKey(t *testing.T) {
	c1 := mustCipher(t)
	c2, err := NewCipher("ffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffffff")
	if err != nil {
		t.Fatalf("NewCipher() error: %v", err)
	}
	ct, err := c1.Encrypt([]byte("secret-token"))
	if err != nil {
		t.Fatalf("Encrypt() error: %v", err)
	}
	if _, err := c2.Decrypt(ct); err == nil {
		t.Fatal("Decrypt() must fail with a different key")
	}
}

func TestCipherDecryptTooShort(t *testing.T) {
	c := mustCipher(t)
	if _, err := c.Decrypt([]byte{1, 2, 3}); err == nil {
		t.Fatal("Decrypt() must fail on truncated ciphertext")
	}
}

func TestNewCipherInvalidKey(t *testing.T) {
	tests := []struct {
		name string
		key  string
	}{
		{name: "not hex", key: "zz112233445566778899aabbccddeeff00112233445566778899aabbccddeeff"},
		{name: "too short", key: "aabbcc"},
		{name: "empty", key: ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := NewCipher(tt.key); err == nil {
				t.Fatalf("NewCipher(%q) error = nil, want error", tt.key)
			}
		})
	}
}

func mustCipher(t *testing.T) *Cipher {
	t.Helper()
	c, err := NewCipher("00112233445566778899aabbccddeeff00112233445566778899aabbccddeeff")
	if err != nil {
		t.Fatalf("NewCipher() error: %v", err)
	}
	return c
}
