# Migrations owned by crew-control, applied from jdwlabs/platform

crew-control does not run migrations. The `minecraft` schema is applied by the
Flyway job in `jdwlabs/platform`
(`tenants/jdwillmsen/services/jdwillmsen-schemas/postInstall/`), which reads
every migration from the ConfigMap `jdwillmsen-migrations` in
`migrations-configmap.yaml`. The files here are the reviewed source; the
platform repo is where they ship.

| File | Goes to |
| --- | --- |
| `V11__minecraft_crew_events.sql` | The plain SQL: what the DB tests apply to a throwaway database. |
| `V11__minecraft_crew_events.configmap.yaml` | The same SQL as the entry to paste: append it to the end of `data:` in `migrations-configmap.yaml` (after `V10__minecraft_crew_jobs.sql`). |
| `V12__minecraft_crew_event_analytics.sql`, `.configmap.yaml` | Adds the analytic columns and their partial indexes to `crew_event`. Additive and idempotent. Apply after V11; crew-control keeps working on V11 alone. |
| `V13__minecraft_crew_alerts.sql`, `.configmap.yaml` | The `crew_alert` snapshot table. Independent of V11 and V12. |
| `V14__minecraft_crew_position.sql`, `.configmap.yaml` | The `crew_position` table that replay reads. Independent of V11 to V13. Until it is applied, replay serves from a bounded in-memory store. |
| `V15__minecraft_crew_drop_unused_indexes.sql`, `.configmap.yaml` | Drops the seven crew indexes that showed no scans over four weeks in prd. Idempotent. Apply after V12 and V14. |
| `V16__minecraft_crew_export_audit.sql`, `.configmap.yaml` | The `crew_export_audit` table, one row per event-window export. Independent of the others. Until it is applied the export still works and only the log line records it. |
| `V17__minecraft_crew_worlds.sql`, `.configmap.yaml` | A `world` column (default `crew-lab`) on the seven crew tables, the ledger's world-keyed unique indexes, and the empty `crew_world` and `crew_unit` tables. Needs V16 first only for version order. |
| `V18__minecraft_crew_event_world_index.sql`, `.configmap.yaml` | `(world, at, id)` on `crew_event`, built concurrently. The Flyway job needs `FLYWAY_POSTGRESQL_TRANSACTIONAL_LOCK=false`. |
| `V19__minecraft_crew_position_world_index.sql`, `.configmap.yaml` | The same on `crew_position`. |
| `V20__minecraft_crew_stock_claims.sql`, `.configmap.yaml` | The `crew_stock_claim`, `crew_chest_lease` and `crew_claim_watch` tables behind shared chests. Independent of the others. Until it is applied every unit is told protection is off and chests work as before. |

Migrations only add: a test fails on a `DROP`, `DELETE`, `UPDATE`, `RENAME` or
`ALTER COLUMN`. The one exception is V15, which a test limits to dropping
indexes.

A platform PR that adds an entry must keep it byte-identical to the plain file
apart from the four-space indent; a test here
(`internal/events/migration_test.go`) fails if the two files here drift.
Flyway versions are global, so check the ConfigMap for a V11 before opening
that PR. No grant is needed: V2's default privileges give `app` the schema.
