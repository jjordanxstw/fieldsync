# 8. Add-wins sets for patient tags

- Status: Accepted
- Date: 2026-12-04

## Context

[ADR 0002](0002-change-based-sync-with-field-level-conflict-policies.md)
lists the add-wins set among the conflict policies, and the roadmap plans it
for Phase 3. No field used it yet. The only set field, `patient.allergies`,
is `review_required`, because a combined allergy list must be checked by a
health worker.

Mobile clinics also mark patients with working labels: due for a follow-up
visit, needs a home visit, enrolled in a hypertension programme. Several
health workers add and remove these labels offline. Losing a label that
someone else added is a real problem (a follow-up is missed), while a stale
label is cheap to remove later. Asking a person to review every concurrent
label edit would be noise.

Whole-set last-writer-wins, as used in Phase 2, loses the other device's
additions. A set needs per-item merging.

## Decision

- Add an optional `tags` field to `patient`: a `string_set` with the new
  `add_wins` policy. `allergies` stays `review_required`.
- `add_wins` is an **observed-remove set** (OR-Set):
  - A mutation carries a set operation, `{ "add": [...], "remove": [...] }`,
    instead of a whole value.
  - Each addition is tagged with the HLC of the write that made it. HLCs are
    unique, so they work as the unique tags an OR-Set needs.
  - A removal cancels the tags its writer had seen for the item, listed in
    the mutation's `base`. An item stays in the set while it has a tag that
    no removal cancelled, so concurrent additions are all kept and an
    addition beats a concurrent removal.
- Replicas store the tags per item (`item_tags`). The change log records the
  effective operation and the tags each removal cancelled, so devices apply
  exactly what the server applied.
- The app keeps working with whole sets in the UI. The repository turns an
  edited set into a set operation and computes the base from the item tags.

## Alternatives considered

- **Make `allergies` an add-wins set.** Additions from both sides would be
  kept automatically, but a removal of an allergy that someone else
  re-confirmed at the same time would be resolved by a rule instead of a
  person. Clinical safety favours review.
- **Union of concurrent whole-set writes.** Simple, but it resurrects items
  that one side removed and the other merely kept, and the merged value has
  no HLC of its own, so the server would have to mint one.
- **Per-item last-writer-wins (LWW-element set).** Needs only one timestamp
  per item, but with skewed clocks an addition from a device whose clock is
  behind loses to a concurrent removal, which is the opposite of add-wins.
- **Remove-wins set.** Concurrent removals would hide additions, which is
  the riskier failure for follow-up labels.

## Consequences

- The value of an `add_wins` field in a mutation is an operation, not a
  value, so validation and both implementations treat these fields
  specially. This is part of protocol v2.
- Every record table gets an `item_tags` column on the server and on the
  device, and the patient tables get a `tags` column.
- Tags grow only with concurrent additions of the same item and shrink with
  removals, so `item_tags` stays small.
- Concurrent additions can push a set past 50 items. The limit applies to
  each list in an operation, not to the merged set.
- Adding the field is a product decision as much as a technical one: it is
  recorded here so it can be confirmed or replaced by a better use of the
  policy.
