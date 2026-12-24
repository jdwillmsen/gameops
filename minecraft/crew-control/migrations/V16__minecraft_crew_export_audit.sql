-- One row per event-window export: who took which window out, never what was
-- in it. The log line says the same, but logs age out and this does not rely
-- on them. Rows are few (an operator's own action), so retention is not pruned.
--
-- unit and job_id say which the export was asked for; the other is null.
--
-- All objects live in the existing minecraft schema, so V2's default
-- privileges for app already cover them.
CREATE TABLE IF NOT EXISTS minecraft.crew_export_audit
(
    id        BIGINT      NOT NULL GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    at        TIMESTAMPTZ NOT NULL,
    operator  TEXT        NOT NULL,
    window_id TEXT        NOT NULL,
    unit      TEXT,
    job_id    UUID,
    since     TIMESTAMPTZ NOT NULL,
    until     TIMESTAMPTZ NOT NULL,
    lines     INTEGER     NOT NULL
);
