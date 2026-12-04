-- +goose Up

-- item_tags: for add_wins fields, the addition tags of every item, as a JSON
-- object of field name to an object of item to HLC strings
-- (docs/sync-protocol.md#merging-writes).
ALTER TABLE patients ADD COLUMN item_tags jsonb NOT NULL DEFAULT '{}';
ALTER TABLE visits ADD COLUMN item_tags jsonb NOT NULL DEFAULT '{}';
ALTER TABLE vitals ADD COLUMN item_tags jsonb NOT NULL DEFAULT '{}';
ALTER TABLE notes ADD COLUMN item_tags jsonb NOT NULL DEFAULT '{}';

-- Every conflict of a review_required field, open or closed, with the
-- mutations that opened and closed it. candidates holds the competing values,
-- [{"hlc": "...", "value": ...}] in HLC order; a closed conflict keeps the
-- candidates it had when it closed.
CREATE TABLE conflicts (
    id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    entity      text NOT NULL,
    entity_id   uuid NOT NULL,
    field       text NOT NULL,
    candidates  jsonb NOT NULL,
    opened_by   uuid NOT NULL REFERENCES mutations (id),
    opened_at   timestamptz NOT NULL DEFAULT now(),
    updated_at  timestamptz NOT NULL DEFAULT now(),
    resolved_by uuid REFERENCES mutations (id),
    resolved_at timestamptz,
    CHECK ((resolved_by IS NULL) = (resolved_at IS NULL))
);
-- A field has at most one open conflict.
CREATE UNIQUE INDEX conflicts_open_idx ON conflicts (entity, entity_id, field) WHERE resolved_by IS NULL;

-- A change also carries the addition tags its removals cancelled and the
-- conflicts it opened, changed or closed (docs/sync-protocol.md#changes).
ALTER TABLE changes ADD COLUMN base jsonb;
ALTER TABLE changes ADD COLUMN conflicts jsonb;

-- +goose Down

ALTER TABLE changes DROP COLUMN conflicts;
ALTER TABLE changes DROP COLUMN base;
DROP TABLE conflicts;
ALTER TABLE notes DROP COLUMN item_tags;
ALTER TABLE vitals DROP COLUMN item_tags;
ALTER TABLE visits DROP COLUMN item_tags;
ALTER TABLE patients DROP COLUMN item_tags;
