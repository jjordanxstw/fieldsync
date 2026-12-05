-- +goose Up

-- Every synced row belongs to a clinic (docs/adr/0011-clinic-tenancy-in-every-table.md).
-- Keys include clinic_id, so the same record or mutation ID in two clinics
-- are different rows, and nothing one clinic does can collide with or
-- reveal another clinic's data. Rows written before tenancy move to a
-- clinic created for them.
INSERT INTO clinics (id, name)
SELECT '00000000-0000-0000-0000-000000000000', 'Data from before tenancy'
WHERE EXISTS (SELECT 1 FROM mutations);

-- Foreign keys that point at keys about to change.
ALTER TABLE visits DROP CONSTRAINT visits_patient_id_fkey;
ALTER TABLE vitals DROP CONSTRAINT vitals_visit_id_fkey;
ALTER TABLE notes DROP CONSTRAINT notes_visit_id_fkey;
ALTER TABLE changes DROP CONSTRAINT changes_mutation_id_fkey;
ALTER TABLE conflicts DROP CONSTRAINT conflicts_opened_by_fkey;
ALTER TABLE conflicts DROP CONSTRAINT conflicts_resolved_by_fkey;

ALTER TABLE patients ADD COLUMN clinic_id uuid;
ALTER TABLE visits ADD COLUMN clinic_id uuid;
ALTER TABLE vitals ADD COLUMN clinic_id uuid;
ALTER TABLE notes ADD COLUMN clinic_id uuid;
ALTER TABLE mutations ADD COLUMN clinic_id uuid;
ALTER TABLE changes ADD COLUMN clinic_id uuid;
ALTER TABLE conflicts ADD COLUMN clinic_id uuid;

UPDATE patients SET clinic_id = '00000000-0000-0000-0000-000000000000';
UPDATE visits SET clinic_id = '00000000-0000-0000-0000-000000000000';
UPDATE vitals SET clinic_id = '00000000-0000-0000-0000-000000000000';
UPDATE notes SET clinic_id = '00000000-0000-0000-0000-000000000000';
UPDATE mutations SET clinic_id = '00000000-0000-0000-0000-000000000000';
UPDATE changes SET clinic_id = '00000000-0000-0000-0000-000000000000';
UPDATE conflicts SET clinic_id = '00000000-0000-0000-0000-000000000000';

ALTER TABLE patients ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);
ALTER TABLE visits ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);
ALTER TABLE vitals ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);
ALTER TABLE notes ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);
ALTER TABLE mutations ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);
ALTER TABLE changes ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);
ALTER TABLE conflicts ALTER COLUMN clinic_id SET NOT NULL, ADD FOREIGN KEY (clinic_id) REFERENCES clinics (id);

ALTER TABLE patients DROP CONSTRAINT patients_pkey, ADD PRIMARY KEY (clinic_id, id);
ALTER TABLE visits DROP CONSTRAINT visits_pkey, ADD PRIMARY KEY (clinic_id, id);
ALTER TABLE vitals DROP CONSTRAINT vitals_pkey, ADD PRIMARY KEY (clinic_id, id);
ALTER TABLE notes DROP CONSTRAINT notes_pkey, ADD PRIMARY KEY (clinic_id, id);
ALTER TABLE mutations DROP CONSTRAINT mutations_pkey, ADD PRIMARY KEY (clinic_id, id);

ALTER TABLE visits ADD FOREIGN KEY (clinic_id, patient_id) REFERENCES patients (clinic_id, id);
ALTER TABLE vitals ADD FOREIGN KEY (clinic_id, visit_id) REFERENCES visits (clinic_id, id);
ALTER TABLE notes ADD FOREIGN KEY (clinic_id, visit_id) REFERENCES visits (clinic_id, id);
ALTER TABLE changes ADD FOREIGN KEY (clinic_id, mutation_id) REFERENCES mutations (clinic_id, id);
ALTER TABLE conflicts ADD FOREIGN KEY (clinic_id, opened_by) REFERENCES mutations (clinic_id, id);
ALTER TABLE conflicts ADD FOREIGN KEY (clinic_id, resolved_by) REFERENCES mutations (clinic_id, id);

DROP INDEX visits_patient_id_idx;
DROP INDEX vitals_visit_id_idx;
DROP INDEX notes_visit_id_idx;
DROP INDEX conflicts_open_idx;
CREATE INDEX visits_patient_id_idx ON visits (clinic_id, patient_id);
CREATE INDEX vitals_visit_id_idx ON vitals (clinic_id, visit_id);
CREATE INDEX notes_visit_id_idx ON notes (clinic_id, visit_id);
CREATE UNIQUE INDEX conflicts_open_idx ON conflicts (clinic_id, entity, entity_id, field) WHERE resolved_by IS NULL;
-- Pull reads one clinic's changes in sequence order.
CREATE INDEX changes_clinic_seq_idx ON changes (clinic_id, seq);

-- +goose Down

-- Not reversible: once two clinics hold rows with the same ID, the keys of
-- the earlier schema cannot be restored without losing data.
