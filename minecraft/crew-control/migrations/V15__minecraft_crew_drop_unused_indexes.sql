-- Drops the crew telemetry indexes that no query uses.
--
-- pg_stat_user_indexes showed 0 scans for each of these on the primary and
-- both replicas, with statistics never reset, over the four weeks from
-- 2026-11-08 to 2026-12-06. Together they are about 1.8 GB of the crew tables
-- and are written on every insert. The explorer's unit, severity, reason,
-- outcome, session and cause filters, and replay's unit filter, still work
-- without them, served by the (at, id) index that bounds every such query.
--
-- Kept: each table's primary key and (at, id) index, which serve the
-- unfiltered pages and the retention delete, and crew_event_kind_at_idx,
-- which is scanned.
--
-- A plain DROP INDEX runs in Flyway's transaction, so all seven go or none
-- do. Each holds an ACCESS EXCLUSIVE lock on its table only for the catalog
-- change. The lock timeout stops the drop from queueing the 2-second
-- position writer behind a long query; on a timeout the job fails and the
-- next sync retries.
SET LOCAL lock_timeout = '5s';

DROP INDEX IF EXISTS minecraft.crew_position_unit_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_unit_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_severity_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_reason_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_outcome_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_session_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_cause_idx;
