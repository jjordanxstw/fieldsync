package store_test

import (
	"errors"
	"testing"
	"time"

	"github.com/jjordanxstw/fieldsync/server/internal/auth"
	"github.com/jjordanxstw/fieldsync/server/internal/store"
	"github.com/jjordanxstw/fieldsync/server/internal/store/storetest"
)

const clinicID = "01a23933-6800-7000-8000-0000000000c1"

func TestRegisterDeviceUsesEnrollmentCodes(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	if err := s.CreateClinic(ctx, clinicID, "Riverside mobile unit"); err != nil {
		t.Fatal(err)
	}
	code := auth.Hash("7KQF9M2XT4BD")
	if err := s.CreateEnrollmentCode(ctx, clinicID, code, 2, now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}

	got, err := s.RegisterDevice(ctx, deviceA, code, auth.Hash("secret-a"), now)
	if err != nil || got != clinicID {
		t.Fatalf("RegisterDevice() = %q, %v", got, err)
	}
	// A device that is already registered does not use up the code.
	if _, err := s.RegisterDevice(ctx, deviceA, code, auth.Hash("other"), now); !errors.Is(err, store.ErrDeviceExists) {
		t.Errorf("second registration: err = %v, want ErrDeviceExists", err)
	}
	if _, err := s.RegisterDevice(ctx, deviceB, code, auth.Hash("secret-b"), now); err != nil {
		t.Fatalf("second use of the code: %v", err)
	}
	if _, err := s.RegisterDevice(ctx, "01a23933-6800-7000-8000-0000000000d4", code, auth.Hash("x"), now); !errors.Is(err, store.ErrEnrollmentInvalid) {
		t.Errorf("a used-up code: err = %v, want ErrEnrollmentInvalid", err)
	}

	creds, err := s.Credentials(ctx, deviceA)
	if err != nil || creds.ClinicID != clinicID || creds.Revoked || !auth.HashMatches("secret-a", creds.SecretHash) {
		t.Fatalf("Credentials() = %+v, %v", creds, err)
	}
	if err := s.RevokeDevice(ctx, deviceA); err != nil {
		t.Fatal(err)
	}
	if err := s.RevokeDevice(ctx, deviceA); err != nil {
		t.Errorf("revoking twice: %v", err)
	}
	if creds, _ := s.Credentials(ctx, deviceA); !creds.Revoked {
		t.Error("a revoked device is not marked revoked")
	}
}

func TestRegisterDeviceRejectsBadCodes(t *testing.T) {
	s := storetest.New(t)
	ctx := t.Context()
	now := time.Date(2026, 12, 4, 8, 0, 0, 0, time.UTC)
	if err := s.CreateClinic(ctx, clinicID, "Hilltop"); err != nil {
		t.Fatal(err)
	}
	expired := auth.Hash("EXPIRED00000")
	if err := s.CreateEnrollmentCode(ctx, clinicID, expired, 5, now); err != nil {
		t.Fatal(err)
	}
	for name, code := range map[string][]byte{"unknown": auth.Hash("UNKNOWN00000"), "expired": expired} {
		if _, err := s.RegisterDevice(ctx, deviceA, code, auth.Hash("s"), now); !errors.Is(err, store.ErrEnrollmentInvalid) {
			t.Errorf("%s code: err = %v, want ErrEnrollmentInvalid", name, err)
		}
	}
	if err := s.CreateEnrollmentCode(ctx, "01a23933-6800-7000-8000-0000000000c9", auth.Hash("A"), 1, now); !errors.Is(err, store.ErrUnknownClinic) {
		t.Errorf("code for an unknown clinic: err = %v", err)
	}
	if _, err := s.Credentials(ctx, deviceA); !errors.Is(err, store.ErrUnknownDevice) {
		t.Errorf("Credentials of an unknown device: err = %v", err)
	}
	if err := s.RevokeDevice(ctx, deviceA); !errors.Is(err, store.ErrUnknownDevice) {
		t.Errorf("RevokeDevice of an unknown device: err = %v", err)
	}
}
