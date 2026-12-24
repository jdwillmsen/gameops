# Crew metrics

Two sources. The console's history comes from **crew-control's** series, which
the cluster Prometheus scrapes. Each **unit** also serves `/metrics` on its own
port; nothing scrapes it yet, so these are readable only from inside the
cluster until the chart adds a monitor. Neither route is public.

## Unit counters

Exact counts made where the thing happens. They reset when the unit restarts.
The unit's id is not a label: a scrape of the pod supplies it.

| Name | Labels | Unit | Meaning |
|---|---|---|---|
| `crew_tasks_finished_total` | `kind` (task template), `outcome` (`done`, `failed`, `cancelled`, `idle`) | tasks | Tasks that ended. `idle` is a haul that succeeded within 2 s, having found nothing to move; `done` leaves it out |
| `crew_task_failures_total` | `kind`, `reason` (closed reason code) | tasks | Tasks that failed |
| `crew_items_crafted_total` | `item` | items | Items the unit crafted |
| `crew_travel_blocks_total` | none | blocks | Horizontal distance moved by the unit's own inputs; teleports and rides add nothing |
| `crew_kit_failures_total` | `reason` (closed reason code) | visits | Kit visits that failed |

## Fleet series in the console

`GET /v1/metrics/query` serves these names, and the dashboard's **Metric
history** panel draws them for a signed-in operator.

| Metric | Per unit | Meaning |
|---|---|---|
| `throughput` | yes | Tasks done per minute |
| `success_rate` | yes | Done over done plus failed |
| `failures` | no, by reason | Failed tasks in the window |
| `idle_time` | yes | Share of the window spent idle, 0 to 1 |
| `items_gathered` | yes | Items gained while gathering, in the window |
| `deaths` | yes | Deaths in the window |
| `units_online` | no | Units online |

Each point covers a window of the last 5 minutes or the step, whichever is
longer, so where the step is shorter than 5 minutes neighbouring counts overlap
and must not be added up.
