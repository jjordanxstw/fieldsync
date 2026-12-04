-- +goose Up

-- One table per entity, with a column per field from the domain schema
-- (server/internal/domain) and field_hlcs: the HLC of the write that last set
-- each field, as a JSON object of field name to HLC string.

CREATE TABLE patients (
    id            uuid PRIMARY KEY,
    given_name    text NOT NULL,
    family_name   text NOT NULL,
    sex           text NOT NULL CHECK (sex IN ('female', 'male', 'other', 'unknown')),
    date_of_birth date,
    phone         text,
    village       text,
    allergies     text[],
    field_hlcs    jsonb NOT NULL DEFAULT '{}'
);

CREATE TABLE visits (
    id         uuid PRIMARY KEY,
    patient_id uuid NOT NULL REFERENCES patients (id),
    visited_at timestamptz NOT NULL,
    location   text,
    reason     text,
    field_hlcs jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX visits_patient_id_idx ON visits (patient_id);

CREATE TABLE vitals (
    id             uuid PRIMARY KEY,
    visit_id       uuid NOT NULL REFERENCES visits (id),
    recorded_at    timestamptz NOT NULL,
    systolic_mmhg  integer,
    diastolic_mmhg integer,
    pulse_bpm      integer,
    temperature_c  double precision,
    weight_kg      double precision,
    field_hlcs     jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX vitals_visit_id_idx ON vitals (visit_id);

CREATE TABLE notes (
    id         uuid PRIMARY KEY,
    visit_id   uuid NOT NULL REFERENCES visits (id),
    author     text NOT NULL,
    body       text NOT NULL,
    written_at timestamptz NOT NULL,
    field_hlcs jsonb NOT NULL DEFAULT '{}'
);
CREATE INDEX notes_visit_id_idx ON notes (visit_id);

-- Every applied mutation ID, so a retried mutation is applied at most once.
CREATE TABLE mutations (
    id          uuid PRIMARY KEY,
    device_id   uuid NOT NULL,
    entity      text NOT NULL,
    entity_id   uuid NOT NULL,
    hlc         text NOT NULL,
    received_at timestamptz NOT NULL DEFAULT now()
);

-- The append-only change log that devices pull from, in sequence order.
CREATE TABLE changes (
    seq         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    mutation_id uuid NOT NULL REFERENCES mutations (id),
    entity      text NOT NULL,
    entity_id   uuid NOT NULL,
    op          text NOT NULL CHECK (op IN ('create', 'update')),
    hlc         text NOT NULL,
    fields      jsonb NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now()
);

-- +goose Down

DROP TABLE changes;
DROP TABLE mutations;
DROP TABLE notes;
DROP TABLE vitals;
DROP TABLE visits;
DROP TABLE patients;
