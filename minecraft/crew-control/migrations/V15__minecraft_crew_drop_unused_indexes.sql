-- Drops the crew telemetry indexes that no query uses.
--
-- pg_stat_user_indexes showed 0 scans for each of these on the primary
-- (statistics never reset, up since 2026-11-08) and on both replicas through
-- 2026-12-06. Together they are about 1.8 GB of the crew tables and are
-- written on every insert.
--
-- Kept: each table's primary key and (at, id) index, which serve the
-- unfiltered pages and the retention delete, and crew_event_kind_at_idx,
-- which is scanned. A unit, severity, reason, outcome, session or cause
-- filter now walks the (at, id) index, which is fast for the console's
-- bounded windows but can hit the store's query timeout on an API call that
-- filters without since and until.
--
-- A plain DROP INDEX runs in Flyway's transaction, so all seven go or none
-- do. Each ACCESS EXCLUSIVE lock is held until commit, and writers queue
-- behind a drop that is waiting for a lock. The lock timeout keeps that wait
-- under the writers' own 5 s timeout; on a timeout the migration rolls back
-- whole and the Job retries it.
SET LOCAL lock_timeout = '2s';

DROP INDEX IF EXISTS minecraft.crew_position_unit_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_unit_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_severity_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_reason_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_outcome_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_session_at_idx;
DROP INDEX IF EXISTS minecraft.crew_event_cause_idx;
