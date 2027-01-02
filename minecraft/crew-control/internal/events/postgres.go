package events

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/prune"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/work"
	"github.com/jdwillmsen/gameops/minecraft/crew-control/internal/worldcol"
)

const (
	eventTable = "minecraft.crew_event"

	eventColumns = "id, unit, at, kind, severity, task_id, job_id, x, y, z, payload"
	// analyticColumns exist from the V12 migration on.
	analyticColumns = ", reason_code, duration_ms, attempt, session_id, crew_version, cause_ref, outcome"

	// A table without the analytic columns is rechecked this often, so
	// applying the migration takes effect without a restart.
	extProbeEvery = time.Minute

	// Every append holds this advisory lock from before its ids are handed
	// out until it commits, so rows become visible in id order and a reader
	// that has passed an id never finds a lower one appear behind it. It must
	// only ever be taken and released within one message to the database: a
	// lock waiting on the client's next one outlives a client whose node died
	// until TCP gives up, hours later.
	appendLock int64 = 0x6372657765767400
)

// A database that hangs rather than refusing connections would otherwise
// hold a request, and a pool slot, forever instead of answering
// "unavailable".
var queryTimeout = 5 * time.Second

// lockWait is how long an append waits behind another before it fails as it
// would with the database down, well inside queryTimeout so one stuck writer
// cannot take the whole budget.
var lockWait = 2 * time.Second

// Postgres keeps the event stream in the shared database. It borrows the
// work store's pool, so it neither opens nor closes connections.
type Postgres struct {
	pool *pgxpool.Pool

	// The analytic columns arrive with a later migration than the table, and
	// a deployment can run ahead of it: reading or writing a column that is
	// not there would fail every append and every query, not just the
	// analytic ones.
	extMu      sync.Mutex
	extKnown   bool
	extChecked time.Time
}

var _ Store = (*Postgres)(nil)

func NewPostgres(pool *pgxpool.Pool) *Postgres { return &Postgres{pool: pool} }

// extended reports whether the analytic columns exist. A probe that fails
// counts as "no": the store then behaves as the first schema did, and the
// next call after extProbeEvery looks again.
func (p *Postgres) extended(ctx context.Context) bool {
	p.extMu.Lock()
	defer p.extMu.Unlock()
	if p.extKnown || (!p.extChecked.IsZero() && time.Since(p.extChecked) < extProbeEvery) {
		return p.extKnown
	}
	p.extChecked = time.Now()
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	err := p.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM information_schema.columns
		WHERE table_schema = 'minecraft' AND table_name = 'crew_event' AND column_name = 'cause_ref')`).Scan(&p.extKnown)
	if err != nil {
		p.extKnown = false
	}
	return p.extKnown
}

func wrap(err error) error {
	if err != nil && !errors.Is(err, work.ErrUnavailable) && work.IsUnavailable(err) {
		return fmt.Errorf("%w: %v", work.ErrUnavailable, err)
	}
	return err
}

func (p *Postgres) Append(ctx context.Context, ev []Event) error {
	if len(ev) == 0 {
		return nil
	}
	if hasNUL(ev) {
		return errBadRow
	}
	ext := p.extended(ctx)
	worlds := worldcol.For(p.pool)
	world, err := worlds.Present(ctx)
	if err != nil {
		return wrap(err)
	}
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	// One insert for the whole batch: the poller hands over a tick's worth
	// at a time and a unit posts a list, and a row-per-exec round trip per
	// event would turn either into a burst of connections held for no reason.
	rows := make([][]any, 0, len(ev))
	for _, e := range ev {
		payload := []byte(e.Payload)
		if len(payload) == 0 {
			payload = []byte("{}")
		}
		var pos [3]*float64
		if e.Pos != nil {
			// A position is three nullable columns, not one, so an event
			// without a place reads back without one however it was written.
			pos = [3]*float64{&e.Pos.X, &e.Pos.Y, &e.Pos.Z}
		}
		// A byte slice would be written as bytea, which jsonb refuses.
		row := []any{e.Unit, e.At, e.Kind, e.Severity, e.TaskID, e.JobID,
			pos[0], pos[1], pos[2], string(payload)}
		if ext {
			row = append(row, nullable(e.ReasonCode), e.DurationMS, e.Attempt, nullable(e.SessionID),
				nullable(e.CrewVersion), e.CauseRef, nullable(e.Outcome))
		}
		if world {
			row = append(row, worlds.Of(e.Unit))
		}
		rows = append(rows, row)
	}
	cols := []string{"unit", "at", "kind", "severity", "task_id", "job_id", "x", "y", "z", "payload"}
	if ext {
		cols = append(cols, "reason_code", "duration_ms", "attempt", "session_id", "crew_version", "cause_ref", "outcome")
	}
	if world {
		cols = append(cols, "world")
	}
	link := ext && needsCauseLink(ev)
	// Read before the insert, so every row past it is this batch's or a later
	// one's, and linking a later one again changes nothing.
	var floor int64
	if link {
		if err := p.pool.QueryRow(ctx, `SELECT COALESCE(max(id), 0) FROM `+eventTable).Scan(&floor); err != nil {
			return wrap(err)
		}
	}
	if err := p.insert(ctx, cols, rows); err != nil {
		return wrap(err)
	}
	if !link {
		return nil
	}
	// Ids are assigned by the table, so a failure cannot name its cause
	// before the batch is in. The batch commits first and the link follows as
	// its own statement: a link that fails or times out must not turn a
	// stored batch into a rejected one, which would divert every later batch
	// to memory. The bound on c.at keeps the lookup inside the window instead
	// of walking the unit's whole history. An unlinked failure only loses its
	// explanation, so the error is not returned.
	_, _ = p.pool.Exec(ctx, linkCausesSQL, floor, causeKindList(), CauseWindow)
	return nil
}

// insert writes the batch under appendLock as one simple-protocol query, which
// the database reads whole before running any of it and commits without
// hearing from the client again. The values are quoted into the text by pgx,
// which that protocol needs.
func (p *Postgres) insert(ctx context.Context, cols []string, rows [][]any) error {
	var sql strings.Builder
	fmt.Fprintf(&sql, `SET LOCAL lock_timeout = %d; SELECT pg_advisory_xact_lock(%d); INSERT INTO %s (%s) VALUES `,
		lockWait.Milliseconds(), appendLock, eventTable, strings.Join(cols, ", "))
	args := []any{pgx.QueryExecModeSimpleProtocol}
	for i, row := range rows {
		if i > 0 {
			sql.WriteByte(',')
		}
		for j, v := range row {
			args = append(args, v)
			sep := ","
			if j == 0 {
				sep = "("
			}
			fmt.Fprintf(&sql, "%s$%d", sep, len(args)-1)
		}
		sql.WriteByte(')')
	}
	_, err := p.pool.Exec(ctx, sql.String(), args...)
	return err
}

// hasNUL reports a byte no column takes, which would break the query it is
// quoted into rather than come back as bad data.
func hasNUL(ev []Event) bool {
	for _, e := range ev {
		if strings.ContainsRune(e.Unit+e.Kind+e.Severity+e.ReasonCode+e.SessionID+e.CrewVersion+e.Outcome, 0) ||
			bytes.IndexByte(e.Payload, 0) >= 0 {
			return true
		}
	}
	return false
}

// linkCausesSQL points each new failed task at the latest cause-kind event of
// its unit inside the window before it; LinkCause is the same rule for the
// memory store.
const linkCausesSQL = `UPDATE ` + eventTable + ` f SET cause_ref = (
	SELECT c.id FROM ` + eventTable + ` c
	WHERE c.unit = f.unit AND c.kind = ANY($2) AND c.id <> f.id
	  AND c.at <= f.at AND c.at >= f.at - $3::interval
	ORDER BY c.at DESC, c.id DESC LIMIT 1)
WHERE f.id > $1 AND f.kind = 'task_failed' AND f.cause_ref IS NULL`

func needsCauseLink(ev []Event) bool {
	for _, e := range ev {
		if e.Kind == "task_failed" && e.CauseRef == nil {
			return true
		}
	}
	return false
}

func causeKindList() []string {
	kinds := make([]string, 0, len(causeKinds))
	for k := range causeKinds {
		kinds = append(kinds, k)
	}
	return kinds
}

// nullable stores an unset string as NULL, so "no reason" is one value in the
// column and an exact filter never has to wonder about the empty string.
func nullable(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func scan(row pgx.Row, ext bool) (Event, error) {
	var (
		e               Event
		x               *float64
		y               *float64
		z               *float64
		dest            = []any{&e.ID, &e.Unit, &e.At, &e.Kind, &e.Severity, &e.TaskID, &e.JobID, &x, &y, &z, &e.Payload}
		rc, sid, cv, oc *string
	)
	if ext {
		dest = append(dest, &rc, &e.DurationMS, &e.Attempt, &sid, &cv, &e.CauseRef, &oc)
	}
	err := row.Scan(dest...)
	if err == nil && ext {
		e.ReasonCode, e.SessionID, e.CrewVersion, e.Outcome = deref(rc), deref(sid), deref(cv), deref(oc)
	}
	if err == nil && x != nil && y != nil && z != nil {
		e.Pos = &Pos{X: *x, Y: *y, Z: *z}
	}
	return e, err
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (p *Postgres) Query(ctx context.Context, q Query) (Page, error) {
	ext := p.extended(ctx)
	// Without the analytic columns a filter on one cannot be answered;
	// ignoring it would return unfiltered history that reads as a match.
	if !ext && (q.ReasonCode != "" || q.Outcome != "" || q.SessionID != "" || q.CauseRef != 0) {
		return Page{}, fmt.Errorf("%w: analytic filters need the extended schema", ErrInvalid)
	}
	if q.World != "" {
		present, err := worldcol.For(p.pool).Present(ctx)
		if err != nil {
			return Page{}, wrap(err)
		}
		if !present {
			return Page{}, fmt.Errorf("%w: the world filter needs the world schema", ErrInvalid)
		}
	}
	limit := defaultLimit
	if q.Limit > 0 {
		limit = min(q.Limit, maxLimit)
	}

	var (
		where []string
		args  []any
	)
	add := func(cond string, v any) {
		args = append(args, v)
		where = append(where, fmt.Sprintf(cond, len(args)))
	}
	if q.World != "" {
		add("world = $%d", q.World)
	}
	if q.Unit != "" {
		add("unit = $%d", q.Unit)
	}
	if q.Kind != "" {
		add("kind = $%d", q.Kind)
	}
	if q.Severity != "" {
		add("severity = $%d", q.Severity)
	}
	if q.ReasonCode != "" {
		add("reason_code = $%d", q.ReasonCode)
	}
	if q.Outcome != "" {
		add("outcome = $%d", q.Outcome)
	}
	if q.SessionID != "" {
		add("session_id = $%d", q.SessionID)
	}
	if q.CauseRef != 0 {
		add("cause_ref = $%d", q.CauseRef)
	}
	if q.JobID != nil {
		add("job_id = $%d", *q.JobID)
	}
	if !q.Since.IsZero() {
		add("at >= $%d", q.Since)
	}
	if !q.Until.IsZero() {
		add("at <= $%d", q.Until)
	}
	if !q.Cursor.At.IsZero() || q.Cursor.ID != 0 {
		// The row comparison is the whole cursor: both columns compare at
		// once, so equal timestamps do not let the same row page twice.
		args = append(args, q.Cursor.At, q.Cursor.ID)
		where = append(where, fmt.Sprintf("(at, id) %s ($%d, $%d)", bound(q.Asc), len(args)-1, len(args)))
	}
	ord := "DESC, id DESC"
	if q.Asc {
		ord = "ASC, id ASC"
	}
	sql := `SELECT ` + columns(ext) + ` FROM ` + eventTable
	if len(where) > 0 {
		sql += ` WHERE ` + strings.Join(where, " AND ")
	}
	sql += fmt.Sprintf(` ORDER BY at %s LIMIT %d`, ord, limit+1)

	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	rows, err := p.pool.Query(ctx, sql, args...)
	if err != nil {
		return Page{}, wrap(err)
	}
	events, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) { return scan(r, ext) })
	if err != nil {
		return Page{}, wrap(err)
	}
	var next *Cursor
	if len(events) > limit {
		last := events[limit-1]
		next = &Cursor{At: last.At, ID: last.ID}
		events = events[:limit]
	}
	return Page{Events: events, Next: next}, nil
}

func columns(ext bool) string {
	if ext {
		return eventColumns + analyticColumns
	}
	return eventColumns
}

// bound is the strict half-open comparison a keyset cursor walks: after the
// cursor ascending, before it descending.
func bound(asc bool) string {
	if asc {
		return ">"
	}
	return "<"
}

// pruneChunk bounds one delete statement: a month of history is deleted a
// slice at a time so no statement holds row locks or writes WAL for the whole
// backlog, which matters most on the first pass after a long outage.
const pruneChunk = prune.DefaultChunk

// pruneLimits sizes a delete pass. The delete is far slower per row than the
// queryTimeout the other statements share (several indexes to maintain), so it
// has its own timeout and retries a smaller chunk when one still times out.
var pruneLimits = prune.Limits{Chunk: pruneChunk}

// Prune deletes events older than before in chunks, or in a dry run counts
// them and lists the oldest sample of them without touching anything. A real
// pass reports only the count: listing every deleted row would hold them all
// in memory for a report nobody reads. A pass that fails part way still
// reports the rows it removed.
func (p *Postgres) Prune(ctx context.Context, before time.Time, sample int, dryRun bool) (PruneReport, error) {
	if dryRun {
		return p.dryRun(ctx, before, sample)
	}
	n, err := prune.Run(ctx, pruneLimits, func(ctx context.Context, limit int) (int, error) {
		return p.pruneOnce(ctx, before, limit)
	})
	return PruneReport{Pruned: n, Total: n}, wrap(err)
}

func (p *Postgres) pruneOnce(ctx context.Context, before time.Time, limit int) (int, error) {
	// Ordered by id so the chunk is the oldest rows and the primary key
	// answers it without a sort.
	tag, err := p.pool.Exec(ctx, `DELETE FROM `+eventTable+` WHERE id IN (
		SELECT id FROM `+eventTable+` WHERE at < $1 AND (kind <> $3 OR at < $4) ORDER BY id LIMIT $2)`,
		before, limit, KindLifecycle, lifecycleCutoff(before))
	// Unwrapped: prune.Run tells a timeout from other failures by the error.
	return int(tag.RowsAffected()), err
}

func (p *Postgres) dryRun(ctx context.Context, before time.Time, sample int) (PruneReport, error) {
	ext := p.extended(ctx)
	ctx, cancel := context.WithTimeout(ctx, queryTimeout)
	defer cancel()
	var rep PruneReport
	keep := lifecycleCutoff(before)
	if err := p.pool.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind <> $2 OR at < $3),
		count(*) FILTER (WHERE kind = $2 AND at >= $3) FROM `+eventTable+` WHERE at < $1`,
		before, KindLifecycle, keep).Scan(&rep.Total, &rep.Exempted); err != nil {
		return PruneReport{}, wrap(err)
	}
	if sample <= 0 || rep.Total == 0 {
		return rep, nil
	}
	rows, err := p.pool.Query(ctx,
		`SELECT `+columns(ext)+` FROM `+eventTable+` WHERE at < $1 AND (kind <> $3 OR at < $4) ORDER BY at, id LIMIT $2`,
		before, sample, KindLifecycle, keep)
	if err != nil {
		return PruneReport{}, wrap(err)
	}
	rep.Would, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Event, error) { return scan(r, ext) })
	return rep, wrap(err)
}
