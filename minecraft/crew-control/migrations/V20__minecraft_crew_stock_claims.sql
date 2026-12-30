-- Protected stock per unit, and the lease that lets one unit at a time work a
-- chest. Both are new tables, so nothing that exists is locked or rewritten,
-- and a crew-control from before them never names them.
--
-- chest_id is derived from the block's position rather than referring to
-- crew_place, so that a claim outlives a place being renamed or re-seeded.
CREATE TABLE IF NOT EXISTS minecraft.crew_stock_claim
(
    world      TEXT        NOT NULL,
    chest_id   TEXT        NOT NULL,
    item       TEXT        NOT NULL,
    unit_id    TEXT        NOT NULL,
    amount     INTEGER     NOT NULL CHECK (amount >= 0),
    renewed_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (world, chest_id, item, unit_id)
);

CREATE TABLE IF NOT EXISTS minecraft.crew_chest_lease
(
    world      TEXT        NOT NULL,
    chest_id   TEXT        NOT NULL,
    unit_id    TEXT        NOT NULL,
    expires_at TIMESTAMPTZ NOT NULL,
    PRIMARY KEY (world, chest_id)
);
