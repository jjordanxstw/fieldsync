// Package auth issues and checks the credentials devices use to talk to
// the sync API (docs/adr/0010-device-authentication-with-enrollment-codes.md):
// one-time enrollment codes, long-lived device secrets and short-lived
// signed access tokens.
package auth

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// MinKeyLen is the minimum length of a token signing key, in bytes.
const MinKeyLen = 32

// Token errors.
var (
	ErrInvalidToken = errors.New("auth: invalid token")
	ErrExpiredToken = errors.New("auth: token expired")
)

const tokenVersion = "v1"

// Identity is the device a request comes from, and its clinic.
type Identity struct {
	DeviceID string
	ClinicID string
}

type claims struct {
	Device   string `json:"dev"`
	Clinic   string `json:"cln"`
	IssuedAt int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

// Signer issues and verifies access tokens: a version, a base64url JSON
// payload and an HMAC-SHA256 of both, joined with dots. Tokens are not
// encrypted; they carry only IDs.
type Signer struct {
	key []byte
	ttl time.Duration
	now func() time.Time
}

// NewSigner returns a signer with a key of at least MinKeyLen bytes. Tokens
// expire ttl after they are issued. now is the clock; nil means time.Now.
func NewSigner(key []byte, ttl time.Duration, now func() time.Time) (*Signer, error) {
	if len(key) < MinKeyLen {
		return nil, fmt.Errorf("auth: the token key must be at least %d bytes, got %d", MinKeyLen, len(key))
	}
	if ttl <= 0 {
		return nil, fmt.Errorf("auth: token lifetime must be positive, got %s", ttl)
	}
	if now == nil {
		now = time.Now
	}
	return &Signer{key: append([]byte(nil), key...), ttl: ttl, now: now}, nil
}

// Now returns the signer's current time.
func (s *Signer) Now() time.Time {
	return s.now()
}

// TTL returns how long issued tokens are valid.
func (s *Signer) TTL() time.Duration {
	return s.ttl
}

// Issue returns a new access token for id.
func (s *Signer) Issue(id Identity) (string, error) {
	now := s.now()
	payload, err := json.Marshal(claims{
		Device: id.DeviceID, Clinic: id.ClinicID,
		IssuedAt: now.Unix(), Expires: now.Add(s.ttl).Unix(),
	})
	if err != nil {
		return "", fmt.Errorf("auth: encode token: %w", err)
	}
	signed := tokenVersion + "." + base64.RawURLEncoding.EncodeToString(payload)
	return signed + "." + base64.RawURLEncoding.EncodeToString(s.mac(signed)), nil
}

// Verify checks a token's signature and expiry and returns its identity.
func (s *Signer) Verify(token string) (Identity, error) {
	version, rest, ok := strings.Cut(token, ".")
	if !ok || version != tokenVersion {
		return Identity{}, ErrInvalidToken
	}
	payload64, sig64, ok := strings.Cut(rest, ".")
	if !ok {
		return Identity{}, ErrInvalidToken
	}
	sig, err := base64.RawURLEncoding.DecodeString(sig64)
	if err != nil || !hmac.Equal(sig, s.mac(version+"."+payload64)) {
		return Identity{}, ErrInvalidToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(payload64)
	if err != nil {
		return Identity{}, ErrInvalidToken
	}
	var c claims
	if err := json.Unmarshal(payload, &c); err != nil || c.Device == "" || c.Clinic == "" {
		return Identity{}, ErrInvalidToken
	}
	if !s.now().Before(time.Unix(c.Expires, 0)) {
		return Identity{}, ErrExpiredToken
	}
	return Identity{DeviceID: c.Device, ClinicID: c.Clinic}, nil
}

func (s *Signer) mac(data string) []byte {
	h := hmac.New(sha256.New, s.key)
	h.Write([]byte(data))
	return h.Sum(nil)
}
