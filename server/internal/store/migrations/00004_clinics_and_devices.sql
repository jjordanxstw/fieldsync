-- +goose Up

-- Clinics are the tenants of the server. Every device belongs to one.
CREATE TABLE clinics (
    id         uuid PRIMARY KEY,
    name       text NOT NULL CHECK (name <> ''),
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Enrollment codes let a device join a clinic. Only the SHA-256 of the
-- normalized code is stored; the code itself is shown once, to the admin
-- who created it.
CREATE TABLE enrollment_codes (
    code_hash  bytea PRIMARY KEY,
    clinic_id  uuid NOT NULL REFERENCES clinics (id),
    uses_left  integer NOT NULL CHECK (uses_left >= 0),
    expires_at timestamptz NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);

-- Registered devices. secret_hash is the SHA-256 of the device secret,
-- which only the device knows.
CREATE TABLE devices (
    id            uuid PRIMARY KEY,
    clinic_id     uuid NOT NULL REFERENCES clinics (id),
    secret_hash   bytea NOT NULL,
    registered_at timestamptz NOT NULL DEFAULT now(),
    revoked_at    timestamptz
);
CREATE INDEX devices_clinic_id_idx ON devices (clinic_id);

-- +goose Down

DROP TABLE devices;
DROP TABLE enrollment_codes;
DROP TABLE clinics;
