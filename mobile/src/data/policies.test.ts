import type { Mutation } from '../domain/types';
import { BASE_TIME, openTestStore, type TestStore } from '../testing/store';
import { listConflicts } from './conflicts';
import { listRejected, moveToRejected, peekOutbox } from './outbox';
import { applyChangeToRecord, readState } from './records';
import { type CreateInput, NoOpenConflictError, RecordNotFoundError } from './repository';

const amara: CreateInput<'patient'> = {
  given_name: 'Amara',
  family_name: 'Okafor',
  sex: 'female',
  allergies: ['penicillin'],
};

/** An HLC from another device, earlier than anything this device issues. */
const otherHlc = `${BASE_TIME - 1000}:00000:device-b`;

describe('Repository with conflict policies', () => {
  let store: TestStore;

  beforeEach(async () => {
    store = await openTestStore();
  });

  afterEach(async () => {
    await store.db.close();
  });

  async function lastMutation(): Promise<Mutation> {
    const entries = await peekOutbox(store.db, 100);
    return entries[entries.length - 1].mutation;
  }

  async function clockOf(id: string, field: string): Promise<string> {
    return (await readState(store.db, 'patient', id))!.clocks[field];
  }

  /** Gives a patient an open allergies conflict, as a pull from the server would. */
  async function withConflict(): Promise<string> {
    const patient = await store.repo.create('patient', amara);
    const mine = await clockOf(patient.id, 'allergies');
    await applyChangeToRecord(store.db, {
      mutation_id: '01a23e59-c400-7000-8000-0000000000ff',
      entity: 'patient',
      entity_id: patient.id,
      op: 'update',
      hlc: otherHlc,
      fields: {},
      conflicts: {
        allergies: [
          { hlc: otherHlc, value: [] },
          { hlc: mine, value: ['penicillin'] },
        ],
      },
    });
    store.time.now += 1000;
    return patient.id;
  }

  describe('create', () => {
    it('sends no base and turns tags into an addition', async () => {
      const patient = await store.repo.create('patient', {
        ...amara,
        tags: ['follow-up', 'home-visit', 'follow-up'],
      });

      const mutation = await lastMutation();
      expect(mutation.base).toBeUndefined();
      expect(mutation.fields.tags).toEqual({ add: ['follow-up', 'home-visit'] });
      expect(patient.tags).toEqual(['follow-up', 'home-visit']);
    });

    it('leaves out an empty tag list', async () => {
      await store.repo.create('patient', { ...amara, tags: [] });
      expect(Object.keys((await lastMutation()).fields)).not.toContain('tags');
    });
  });

  describe('update', () => {
    it('bases an allergy edit on the value shown', async () => {
      const patient = await store.repo.create('patient', amara);
      const shown = await clockOf(patient.id, 'allergies');
      store.time.now += 1000;

      await store.repo.update('patient', patient.id, { allergies: ['latex'] });

      expect((await lastMutation()).base).toEqual({ allergies: [shown] });
      expect(await store.repo.conflictCount()).toBe(0);
    });

    it('sends an empty base when the field had no value', async () => {
      const patient = await store.repo.create('patient', { ...amara, allergies: undefined });
      await store.repo.update('patient', patient.id, { allergies: [] });
      expect((await lastMutation()).base).toEqual({ allergies: [] });
    });

    it('sends no base for last-writer-wins fields', async () => {
      const patient = await store.repo.create('patient', amara);
      await store.repo.update('patient', patient.id, { village: 'Riverside' });
      expect((await lastMutation()).base).toBeUndefined();
    });

    it('turns an edited tag list into a set operation based on the removed tags', async () => {
      const patient = await store.repo.create('patient', { ...amara, tags: ['a', 'b'] });
      const created = (await lastMutation()).hlc;
      store.time.now += 1000;

      const updated = await store.repo.update('patient', patient.id, { tags: ['b', 'c'] });

      const mutation = await lastMutation();
      expect(mutation.fields).toEqual({ tags: { add: ['c'], remove: ['a'] } });
      expect(mutation.base).toEqual({ tags: [created] });
      expect(updated.tags).toEqual(['b', 'c']);
    });

    it('queues nothing when the tags only changed order', async () => {
      const patient = await store.repo.create('patient', { ...amara, tags: ['a', 'b'] });
      await store.repo.update('patient', patient.id, { tags: ['b', 'a'] });
      expect(await store.repo.pendingCount()).toBe(1);
    });

    it('keeps a conflict open on an ordinary edit and replaces only the value shown', async () => {
      const id = await withConflict();
      const shown = await clockOf(id, 'allergies');

      await store.repo.update('patient', id, { allergies: ['sulfa'] });

      const mutation = await lastMutation();
      expect(mutation.base).toEqual({ allergies: [shown] });
      const [conflict] = await listConflicts(store.db);
      expect(conflict.candidates).toEqual([
        { hlc: otherHlc, value: [] },
        { hlc: mutation.hlc, value: ['sulfa'] },
      ]);
    });
  });

  describe('resolveConflict', () => {
    it('lists every candidate in the base and closes the conflict at once', async () => {
      const id = await withConflict();
      const shown = await clockOf(id, 'allergies');
      expect(await store.repo.conflictCount()).toBe(1);

      const patient = await store.repo.resolveConflict('patient', id, 'allergies', ['latex']);

      expect((await lastMutation()).base).toEqual({ allergies: [otherHlc, shown].sort() });
      expect(patient.allergies).toEqual(['latex']);
      expect(await store.repo.conflictCount()).toBe(0);
      expect(await store.repo.conflicts()).toEqual([]);
    });

    it('writes the resolution even when it keeps the value shown', async () => {
      const id = await withConflict();
      const pending = await store.repo.pendingCount();

      await store.repo.resolveConflict('patient', id, 'allergies', ['penicillin']);

      expect(await store.repo.pendingCount()).toBe(pending + 1);
      expect((await lastMutation()).fields).toEqual({ allergies: ['penicillin'] });
    });

    it('refuses a field without an open conflict, or a missing record', async () => {
      const patient = await store.repo.create('patient', amara);
      await expect(
        store.repo.resolveConflict('patient', patient.id, 'allergies', []),
      ).rejects.toBeInstanceOf(NoOpenConflictError);
      await expect(
        store.repo.resolveConflict(
          'patient',
          '01a23e22-d580-7000-8000-0000000000aa',
          'allergies',
          [],
        ),
      ).rejects.toBeInstanceOf(RecordNotFoundError);
    });
  });

  describe('rejected changes', () => {
    async function rejectLast(): Promise<Mutation> {
      const entries = await peekOutbox(store.db, 100);
      const entry = entries[entries.length - 1];
      await moveToRejected(
        store.db,
        entry,
        { code: 'not_found', message: 'patient does not exist' },
        new Date(store.time.now).toISOString(),
      );
      return entry.mutation;
    }

    it('keeps the base when a change is rejected and queued again', async () => {
      const patient = await store.repo.create('patient', amara);
      await store.repo.update('patient', patient.id, { allergies: ['latex'] });
      const rejected = await rejectLast();
      expect(await store.repo.rejectedCount()).toBe(1);
      expect((await store.repo.rejected())[0].mutation).toEqual(rejected);

      expect(await store.repo.retryRejected(rejected.id)).toBe(true);

      expect(await store.repo.rejectedCount()).toBe(0);
      expect(await lastMutation()).toEqual(rejected);
      expect(await store.repo.retryRejected(rejected.id)).toBe(false);
    });

    it('forgets a discarded change', async () => {
      await store.repo.create('patient', amara);
      const rejected = await rejectLast();

      expect(await store.repo.discardRejected(rejected.id)).toBe(true);
      expect(await listRejected(store.db)).toEqual([]);
      expect(await store.repo.discardRejected(rejected.id)).toBe(false);
      expect(await store.repo.pendingCount()).toBe(0);
    });
  });
});
