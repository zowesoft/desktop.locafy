# ADR-0026 — Resource samples and process status history

- **Status:** Proposed — implemented on 2026-11-30; operator approval is outstanding
- **Date:** 2026-11-30
- **Feature:** DESK-ANAL-001, DESK-DEVX-001

## Context

ADR-0005 keeps only the current machine reading, and a process state change is
overwritten in the record rather than written down. The Analytics screen could
therefore show today's numbers and a live project table, but not a trend or a
restart history — it said so in prose. Both halves of DESK-ANAL-001 wait on
collection, and PRD section 13 asks for resource and status trends with a
bounded retention.

The questions to settle were: what is sampled, how often, where the rows live,
how long they are kept, and whether free text (an exit error) belongs in the
history.

## Decision

**One machine sample a minute.** The engine writes CPU percentage, memory
used/total and disk used/total into `resource_samples`. A minute keeps a day at
1440 rows — small enough to read without an index trick and detailed enough to
show a spike — while the screen averages to one point per hour so a trend line
stays legible. The sampler records once when it starts, then every minute, and
reads the same sampler the top bar uses, so the machine is measured once rather
than once per consumer.

**A transition is recorded only when it moved the record.** Application and
service supervisors write a `process_events` row after a status update whose
`RowsAffected` is one: starting, running, stopping, stopped and error all
appear, and a duplicate write of the state a record already has does not. The
row copies the name and project at the time of the change, so a removed
application still reads correctly in the history.

**No free text.** The history stores the kind, the record id, the project, the
name, the state and the moment. The engine's exit messages can quote a command
line, and the log store already keeps those with credential masking; copying
them into a second table would widen where a secret could sit.

**One retention, shared.** The history honours the analytics retention
preference (`analytics.retention_days`), the same window the activity ledger
uses. Rows are pruned at startup, immediately when the preference is lowered,
and hourly by the sampler, so a long-running engine trims itself without a
restart.

**Local only.** The rows stay in the local SQLite database and are never sent
anywhere, like the activity ledger they sit beside.

## Consequences

- The Analytics resource cards draw a real 24-hour line instead of "no trend
  yet", and the screen lists the last 50 state changes with their times, next
  to the live table it already had.
- A crash or a restart is visible after the fact: the history outlives the
  process record's own status field.
- The database grows by about 1440 sample rows a day plus one row per
  transition, both bounded by the retention window; the cost is one small
  insert a minute.
- The sample is a machine reading, not a per-project one. Project usage is
  sampled live for the Overview (ADR-0017) but is not written to the history
  yet, so a project-level series cannot be drawn from these rows.

## Open questions for the operator

1. **Project and application series.** Should the history also store each
   project's CPU and memory (one row per project per minute, or only while
   running) so the Overview and Analytics can show a per-project trend?
2. **Sampling interval.** A minute is the default here. Is a shorter interval
   wanted for debugging, with a shorter retention to match, or is a minute
   enough?
3. **Failure detail.** Should a failed start record its exit message after
   being masked by the log store's rules, so the history reads as an
   explanation rather than only a state?
