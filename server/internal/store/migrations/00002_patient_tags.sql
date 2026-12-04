-- +goose Up

-- patient.tags is an add-wins set (docs/sync-protocol.md#add-wins-sets). It
-- is never null: a patient without tags has the empty set.
ALTER TABLE patients ADD COLUMN tags text[] NOT NULL DEFAULT '{}';

-- +goose Down

ALTER TABLE patients DROP COLUMN tags;
