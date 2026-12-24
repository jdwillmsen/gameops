package export

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const auditTable = "minecraft.crew_export_audit"

// Record writes a into the audit table.
func Record(ctx context.Context, pool *pgxpool.Pool, a Audit) error {
	var unit *string
	var job *uuid.UUID
	if a.Unit != "" {
		unit = &a.Unit
	}
	if id, err := uuid.Parse(a.Job); err == nil {
		job = &id
	}
	_, err := pool.Exec(ctx, `INSERT INTO `+auditTable+` (at, operator, window_id, unit, job_id, since, until, lines)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`, a.At, a.Operator, a.WindowID, unit, job, a.From, a.To, a.Lines)
	return err
}
