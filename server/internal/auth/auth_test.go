package auth

import (
	"encoding/base64"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"
)

var testKey = []byte(strings.Repeat("k", MinKeyLen))

func signerAt(t *testing.T, now *time.Time) *Signer {
	t.Helper()
	s, err := NewSigner(testKey, 15*time.Minute, func() time.Time { return *now })
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestTokenRoundTripAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	s := signerAt(t, &now)
	id := Identity{DeviceID: "01a23933-6800-7000-8000-0000000000a1", ClinicID: "01a23933-6800-7000-8000-0000000000c1"}
	token, err := s.Issue(id)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := s.Verify(token); err != nil || got != id {
		t.Fatalf("Verify() = %+v, %v; want %+v", got, err, id)
	}
	now = now.Add(15*time.Minute - time.Second)
	if _, err := s.Verify(token); err != nil {
		t.Errorf("a token one second before expiry: %v", err)
	}
	now = now.Add(time.Second)
	if _, err := s.Verify(token); !errors.Is(err, ErrExpiredToken) {
		t.Errorf("an expired token: err = %v, want ErrExpiredToken", err)
	}
	if s.TTL() != 15*time.Minute || !s.Now().Equal(now) {
		t.Errorf("TTL() = %s, Now() = %s", s.TTL(), s.Now())
	}
}

func TestVerifyRejectsForgedAndMalformedTokens(t *testing.T) {
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	s := signerAt(t, &now)
	token, _ := s.Issue(Identity{DeviceID: "d", ClinicID: "c"})
	parts := strings.Split(token, ".")

	other, _ := NewSigner([]byte(strings.Repeat("x", MinKeyLen)), time.Hour, func() time.Time { return now })
	forged, _ := other.Issue(Identity{DeviceID: "d", ClinicID: "c"})
	otherClinic := base64.RawURLEncoding.EncodeToString([]byte(`{"dev":"d","cln":"other","iat":0,"exp":9999999999}`))
	noClinic := base64.RawURLEncoding.EncodeToString([]byte(`{"dev":"d","iat":0,"exp":9999999999}`))

	for name, bad := range map[string]string{
		"empty":             "",
		"other key":         forged,
		"changed payload":   parts[0] + "." + otherClinic + "." + parts[2],
		"missing claims":    parts[0] + "." + noClinic + "." + parts[2],
		"other version":     "v2." + parts[1] + "." + parts[2],
		"no signature":      parts[0] + "." + parts[1],
		"bad base64":        parts[0] + ".!!!." + parts[2],
		"signature garbage": parts[0] + "." + parts[1] + ".AAAA",
	} {
		if _, err := s.Verify(bad); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("%s: err = %v, want ErrInvalidToken", name, err)
		}
	}
}

func TestNewSignerChecksItsSettings(t *testing.T) {
	if _, err := NewSigner(testKey[:MinKeyLen-1], time.Hour, nil); err == nil {
		t.Error("a short key was accepted")
	}
	if _, err := NewSigner(testKey, 0, nil); err == nil {
		t.Error("a zero lifetime was accepted")
	}
	s, err := NewSigner(testKey, time.Hour, nil)
	if err != nil || time.Since(s.Now()) > time.Minute {
		t.Errorf("default clock: %v, %v", s, err)
	}
}

func TestDeviceSecretsAndHashes(t *testing.T) {
	a, b := NewDeviceSecret(), NewDeviceSecret()
	raw, err := base64.RawURLEncoding.DecodeString(a)
	if err != nil || len(raw) != 32 || a == b {
		t.Fatalf("secrets %q, %q (err %v)", a, b, err)
	}
	if !HashMatches(a, Hash(a)) || HashMatches(b, Hash(a)) || len(Hash(a)) != 32 {
		t.Error("HashMatches does not tell secrets apart")
	}
}

func TestEnrollmentCodes(t *testing.T) {
	format := regexp.MustCompile(`^[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}-[0-9A-HJKMNP-TV-Z]{4}$`)
	seen := map[string]bool{}
	for range 200 {
		code := NewEnrollmentCode()
		if !format.MatchString(code) || seen[code] {
			t.Fatalf("code %q is malformed or repeated", code)
		}
		seen[code] = true
		normalized, ok := NormalizeEnrollmentCode(code)
		if !ok || normalized != strings.ReplaceAll(code, "-", "") {
			t.Fatalf("NormalizeEnrollmentCode(%q) = %q, %v", code, normalized, ok)
		}
	}

	tests := []struct{ in, want string }{
		{"7kqf-9m2x-t4bd", "7KQF9M2XT4BD"},
		{" 7KQF 9M2X T4BD ", "7KQF9M2XT4BD"},
		{"OOOO-IIII-LLLL", "000011111111"},
	}
	for _, tt := range tests {
		if got, ok := NormalizeEnrollmentCode(tt.in); !ok || got != tt.want {
			t.Errorf("NormalizeEnrollmentCode(%q) = %q, %v; want %q", tt.in, got, ok, tt.want)
		}
	}
	for _, bad := range []string{"", "7KQF-9M2X-T4B", "7KQF-9M2X-T4BDE", "7KQF-9M2X-T4BU", "7KQF_9M2X_T4BD"} {
		if got, ok := NormalizeEnrollmentCode(bad); ok {
			t.Errorf("NormalizeEnrollmentCode(%q) accepted it as %q", bad, got)
		}
	}
}
