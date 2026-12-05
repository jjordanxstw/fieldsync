package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Device registration errors.
var (
	// ErrEnrollmentInvalid means the enrollment code is unknown, expired or
	// used up.
	ErrEnrollmentInvalid = errors.New("store: enrollment code is not valid")
	// ErrDeviceExists means a device with this ID is already registered.
	ErrDeviceExists = errors.New("store: device is already registered")
	// ErrUnknownDevice means no device with this ID is registered.
	ErrUnknownDevice = errors.New("store: unknown device")
	// ErrUnknownClinic means no clinic with this ID exists.
	ErrUnknownClinic = errors.New("store: unknown clinic")
)

// DeviceCredentials is what the server keeps to check a device's secret.
type DeviceCredentials struct {
	ClinicID   string
	SecretHash []byte
	Revoked    bool
}

// CreateClinic adds a clinic.
func (s *Store) CreateClinic(ctx context.Context, id, name string) error {
	if _, err := s.pool.Exec(ctx, "INSERT INTO clinics (id, name) VALUES ($1, $2)", id, name); err != nil {
		return fmt.Errorf("create clinic: %w", err)
	}
	return nil
}

// CreateEnrollmentCode stores the hash of an enrollment code that lets up to
// uses devices join a clinic until expiresAt.
func (s *Store) CreateEnrollmentCode(ctx context.Context, clinicID string, codeHash []byte, uses int, expiresAt time.Time) error {
	tag, err := s.pool.Exec(ctx, `
		INSERT INTO enrollment_codes (code_hash, clinic_id, uses_left, expires_at)
		SELECT $1, id, $3, $4 FROM clinics WHERE id = $2`, codeHash, clinicID, uses, expiresAt)
	if err != nil {
		return fmt.Errorf("create enrollment code: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrUnknownClinic
	}
	return nil
}

// RegisterDevice uses one enrollment of the code to register a device with
// the given secret hash, and returns its clinic. Nothing changes if it fails.
func (s *Store) RegisterDevice(ctx context.Context, deviceID string, codeHash, secretHash []byte, now time.Time) (string, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", fmt.Errorf("begin registration: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var clinicID string
	err = tx.QueryRow(ctx, `
		SELECT clinic_id::text FROM enrollment_codes
		WHERE code_hash = $1 AND uses_left > 0 AND expires_at > $2
		FOR UPDATE`, codeHash, now).Scan(&clinicID)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrEnrollmentInvalid
	}
	if err != nil {
		return "", fmt.Errorf("check enrollment code: %w", err)
	}
	tag, err := tx.Exec(ctx, `
		INSERT INTO devices (id, clinic_id, secret_hash, registered_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (id) DO NOTHING`, deviceID, clinicID, secretHash, now)
	if err != nil {
		return "", fmt.Errorf("register device: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return "", ErrDeviceExists
	}
	if _, err := tx.Exec(ctx, "UPDATE enrollment_codes SET uses_left = uses_left - 1 WHERE code_hash = $1", codeHash); err != nil {
		return "", fmt.Errorf("use enrollment code: %w", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return "", fmt.Errorf("commit registration: %w", err)
	}
	return clinicID, nil
}

// Credentials returns what is needed to check a device's secret.
func (s *Store) Credentials(ctx context.Context, deviceID string) (DeviceCredentials, error) {
	var c DeviceCredentials
	err := s.pool.QueryRow(ctx,
		"SELECT clinic_id::text, secret_hash, revoked_at IS NOT NULL FROM devices WHERE id = $1",
		deviceID).Scan(&c.ClinicID, &c.SecretHash, &c.Revoked)
	if errors.Is(err, pgx.ErrNoRows) {
		return DeviceCredentials{}, ErrUnknownDevice
	}
	if err != nil {
		return DeviceCredentials{}, fmt.Errorf("read device: %w", err)
	}
	return c, nil
}

// RevokeDevice stops a device from getting new access tokens. Tokens it
// already has stay valid until they expire.
func (s *Store) RevokeDevice(ctx context.Context, deviceID string) error {
	tag, err := s.pool.Exec(ctx, "UPDATE devices SET revoked_at = coalesce(revoked_at, now()) WHERE id = $1", deviceID)
	if err != nil {
		return fmt.Errorf("revoke device: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrUnknownDevice
	}
	return nil
}
