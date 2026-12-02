package notify

import (
	"context"

	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/db"
)

// PgAuditWriter implements Auditor over pgx — alert firings are audited
// with event type 通知 (design §2.5). Lives in notify because audit is
// already imported here (cycle direction).
type PgAuditWriter struct {
	Pool *db.Pool
}

// WriteNotifyAudit persists one alert event as an audit record.
func (w *PgAuditWriter) WriteNotifyAudit(ctx context.Context, rec audit.AuditRecord) error {
	if w == nil || w.Pool == nil {
		return nil
	}
	_, err := w.Pool.Exec(ctx,
		`INSERT INTO ops_audit_records (object_type, action, result, node_name)
		 VALUES ('通知',$1,$2,$3)`,
		rec.Action, rec.Result, rec.NodeName)
	return err
}
