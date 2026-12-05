package main

import (
	"bytes"
	"context"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
)

type fakeAdminStore struct {
	clinics   map[string]string
	codeHash  []byte
	codeUses  int
	expiresAt time.Time
	revoked   string
	err       error
}

func (f *fakeAdminStore) CreateClinic(_ context.Context, id, name string) error {
	if f.clinics == nil {
		f.clinics = map[string]string{}
	}
	f.clinics[id] = name
	return f.err
}

func (f *fakeAdminStore) CreateEnrollmentCode(_ context.Context, _ string, codeHash []byte, uses int, expiresAt time.Time) error {
	f.codeHash, f.codeUses, f.expiresAt = codeHash, uses, expiresAt
	return f.err
}

func (f *fakeAdminStore) RevokeDevice(_ context.Context, deviceID string) error {
	f.revoked = deviceID
	return f.err
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-4[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)

func runFake(t *testing.T, f *fakeAdminStore, args ...string) (string, string, error) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	now := func() time.Time { return time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC) }
	err := runAdmin(t.Context(), f, args, &stdout, &stderr, now)
	return stdout.String(), stderr.String(), err
}

func TestAdminCreatesClinicsAndCodes(t *testing.T) {
	f := &fakeAdminStore{}
	out, _, err := runFake(t, f, "clinic", "create", "--name", "Riverside mobile unit")
	id := strings.TrimSpace(out)
	if err != nil || !uuidPattern.MatchString(id) || f.clinics[id] != "Riverside mobile unit" {
		t.Fatalf("clinic create: %q, %v, %v", out, err, f.clinics)
	}

	out, stderr, err := runFake(t, f, "enrollment", "create", "--clinic", id, "--uses", "30", "--ttl", "2h")
	code := strings.TrimSpace(out)
	normalized, ok := auth.NormalizeEnrollmentCode(code)
	if err != nil || !ok || !bytes.Equal(f.codeHash, auth.Hash(normalized)) || f.codeUses != 30 {
		t.Fatalf("enrollment create: %q, %v, %+v", out, err, f)
	}
	if want := time.Date(2026, 12, 4, 10, 0, 0, 0, time.UTC); !f.expiresAt.Equal(want) || !strings.Contains(stderr, "2026-12-04T10:00:00Z") {
		t.Errorf("expires at %s (%q), want %s", f.expiresAt, stderr, want)
	}

	if _, _, err := runFake(t, f, "device", "revoke", "01a23933-6800-7000-8000-0000000000a1"); err != nil || f.revoked != "01a23933-6800-7000-8000-0000000000a1" {
		t.Errorf("device revoke: %v, %q", err, f.revoked)
	}
}

func TestAdminRejectsBadCommandLines(t *testing.T) {
	for _, args := range [][]string{
		{"clinic"},
		{"clinic", "create"},
		{"clinic", "rename", "--name", "x"},
		{"enrollment", "create", "--clinic", "nope"},
		{"enrollment", "create", "--clinic", "01a23933-6800-7000-8000-0000000000c1", "--uses", "0"},
		{"enrollment", "create", "--clinic", "01a23933-6800-7000-8000-0000000000c1", "--ttl", "-1h"},
		{"enrollment", "create", "--bogus"},
		{"device", "revoke"},
		{"device", "revoke", "not-a-uuid"},
	} {
		_, stderr, err := runFake(t, &fakeAdminStore{}, args...)
		if !errors.Is(err, errUsage) || stderr == "" {
			t.Errorf("%v: err = %v, stderr %q", args, err, stderr)
		}
	}
}

func TestAdminReportsStoreErrors(t *testing.T) {
	boom := errors.New("connection refused")
	if _, _, err := runFake(t, &fakeAdminStore{err: boom}, "clinic", "create", "--name", "x"); !errors.Is(err, boom) {
		t.Errorf("err = %v", err)
	}
}

func TestIsAdminCommand(t *testing.T) {
	if !isAdminCommand([]string{"clinic", "create"}) || isAdminCommand([]string{"serve"}) || isAdminCommand(nil) {
		t.Error("isAdminCommand misclassifies commands")
	}
}
