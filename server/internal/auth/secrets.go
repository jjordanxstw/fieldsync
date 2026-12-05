package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"strings"
)

// NewDeviceSecret returns a random device secret: 32 bytes, base64url.
func NewDeviceSecret() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b) // crypto/rand.Read never fails
	return base64.RawURLEncoding.EncodeToString(b)
}

// Hash returns the SHA-256 digest of a secret or a normalized enrollment
// code, which is what the database stores. Both have enough entropy that a
// fast hash is appropriate.
func Hash(secret string) []byte {
	sum := sha256.Sum256([]byte(secret))
	return sum[:]
}

// HashMatches reports whether secret hashes to want, in constant time.
func HashMatches(secret string, want []byte) bool {
	return subtle.ConstantTimeCompare(Hash(secret), want) == 1
}

// Enrollment codes use Crockford's base32 alphabet, which leaves out I, L, O
// and U, so a code read aloud or copied by hand is hard to get wrong.
const (
	codeAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	codeLen      = 12 // 60 bits
)

// NewEnrollmentCode returns a random enrollment code formatted for people,
// such as "7KQF-9M2X-T4BD".
func NewEnrollmentCode() string {
	b := make([]byte, codeLen)
	_, _ = rand.Read(b)
	var code strings.Builder
	for i, v := range b {
		if i > 0 && i%4 == 0 {
			code.WriteByte('-')
		}
		code.WriteByte(codeAlphabet[v&31])
	}
	return code.String()
}

// NormalizeEnrollmentCode turns what a person typed into the canonical code:
// upper case, without dashes or spaces, with O read as 0 and I or L as 1.
// It reports false if the result is not a well-formed code.
func NormalizeEnrollmentCode(s string) (string, bool) {
	var out strings.Builder
	for _, r := range strings.ToUpper(s) {
		switch r {
		case '-', ' ':
			continue
		case 'O':
			r = '0'
		case 'I', 'L':
			r = '1'
		}
		if !strings.ContainsRune(codeAlphabet, r) {
			return "", false
		}
		out.WriteRune(r)
	}
	if out.Len() != codeLen {
		return "", false
	}
	return out.String(), true
}
