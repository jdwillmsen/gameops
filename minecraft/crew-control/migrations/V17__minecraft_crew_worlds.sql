-- Which world each crew row came from, and the tables for the registry and
-- lifecycle snapshot. Additive: an older crew-control names none of the new
-- columns, so its rows take the default.
--
-- A constant default is stored in the catalog, so no ALTER here rewrites or
-- scans a table. Each still takes ACCESS EXCLUSIVE, held until this file
-- commits, and writers queue behind one that is waiting. The lock timeout
-- bounds each wait, not their sum, so with several long readers a writer can
-- still pass its own 5 s timeout. On a timeout the migration rolls back whole
-- and the Job retries it.
--
-- The tables are locked in the order crew-control's own transactions take
-- them, which keeps a deadlock unlikely.
SET LOCAL lock_timeout = '2s';

ALTER TABLE minecraft.crew_place
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';
ALTER TABLE minecraft.crew_stock
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';
ALTER TABLE minecraft.crew_job
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';
ALTER TABLE minecraft.crew_work
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';
ALTER TABLE minecraft.crew_alert
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';
ALTER TABLE minecraft.crew_position
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';
ALTER TABLE minecraft.crew_event
    ADD COLUMN IF NOT EXISTS world TEXT NOT NULL DEFAULT 'crew-lab';

-- The ledger's keys with the world in them. The old primary keys stay, so one
-- place id still cannot exist in two worlds; these are what the upserts can
-- move to before a later migration retires the old keys.
CREATE UNIQUE INDEX IF NOT EXISTS crew_place_world_id_idx
    ON minecraft.crew_place (world, id);
CREATE UNIQUE INDEX IF NOT EXISTS crew_stock_world_place_item_idx
    ON minecraft.crew_stock (world, place_id, item);

CREATE TABLE IF NOT EXISTS minecraft.crew_world
(
    id         TEXT        NOT NULL PRIMARY KEY,
    name       TEXT        NOT NULL,
    kind       TEXT        NOT NULL,
    visibility TEXT        NOT NULL,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE TABLE IF NOT EXISTS minecraft.crew_unit
(
    id         TEXT        NOT NULL PRIMARY KEY,
    world      TEXT        NOT NULL DEFAULT 'crew-lab',
    name       TEXT        NOT NULL DEFAULT '',
    role       TEXT        NOT NULL DEFAULT '',
    squad      TEXT,
    state      TEXT        NOT NULL DEFAULT '',
    session_id TEXT,
    retired_at TIMESTAMPTZ,
    updated_at TIMESTAMPTZ NOT NULL DEFAULT now()
);
