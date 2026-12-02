package stats

import (
	"context"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// PgRepo stores snapshots in ops_stat_snapshots (one row per metric).
type PgRepo struct {
	Pool *db.Pool
}

// Compile-time assertion against the interface.
var _ Repo = (*PgRepo)(nil)

// Insert writes one snapshot atomically; re-running at the same minute
// overwrites instead of duplicating.
func (r *PgRepo) Insert(ctx context.Context, at time.Time, c Counts) error {
	tx, err := r.Pool.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for _, m := range Metrics {
		_, err := tx.Exec(ctx,
			`INSERT INTO ops_stat_snapshots (metric, taken_at, value) VALUES ($1,$2,$3)
			 ON CONFLICT (metric, taken_at) DO UPDATE SET value = EXCLUDED.value`,
			m, at, int64(c.Value(m)))
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}

// LatestAt reads the newest snapshot at or before at (one DISTINCT ON query
// for all metrics, then reassembled into Counts).
func (r *PgRepo) LatestAt(ctx context.Context, at time.Time) (Counts, time.Time, bool, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT DISTINCT ON (metric) metric, value, taken_at
		 FROM ops_stat_snapshots
		 WHERE taken_at <= $1
		 ORDER BY metric, taken_at DESC`, at)
	if err != nil {
		return Counts{}, time.Time{}, false, err
	}
	defer rows.Close()

	var c Counts
	var newest time.Time
	found := false
	for rows.Next() {
		var metric string
		var value int64
		var takenAt time.Time
		if err := rows.Scan(&metric, &value, &takenAt); err != nil {
			return Counts{}, time.Time{}, false, err
		}
		found = true
		c.Set(metric, value)
		// 各 metric 的最新时间应当一致（同一事务写入）；取最早的那条作为
		// 基线时间，宁可保守也不高估新鲜度。
		if newest.IsZero() || takenAt.Before(newest) {
			newest = takenAt
		}
	}
	if err := rows.Err(); err != nil {
		return Counts{}, time.Time{}, false, err
	}
	return c, newest, found, nil
}

// PruneBefore drops history beyond the retention window.
func (r *PgRepo) PruneBefore(ctx context.Context, before time.Time) (int64, error) {
	tag, err := r.Pool.Exec(ctx, `DELETE FROM ops_stat_snapshots WHERE taken_at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
