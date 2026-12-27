-- One world's history in time order. CONCURRENTLY so writers are not blocked
-- while a large table is indexed, which is why this file holds one statement:
-- it cannot run inside a transaction, and Flyway needs
-- postgresql.transactional.lock=false or it waits on its own lock for ever.
--
-- There is no IF NOT EXISTS on purpose. A failed build leaves an invalid index
-- behind, and a retry must fail on it rather than record it as done.
CREATE INDEX CONCURRENTLY crew_position_world_at_idx
    ON minecraft.crew_position (world, at, id);
