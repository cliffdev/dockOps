package audit

import (
	"context"
	"fmt"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// PgPartitionStore implements PartitionStore with idempotent DDL. Identifiers
// are validated against the deterministic pattern before interpolation, so a
// crafted name can never inject SQL.
type PgPartitionStore struct {
	Pool *db.Pool
}

var _ PartitionStore = (*PgPartitionStore)(nil)

func (s *PgPartitionStore) EnsurePartition(ctx context.Context, name string, from, to time.Time) error {
	if s == nil || s.Pool == nil {
		return fmt.Errorf("audit partition store unavailable")
	}
	if !ValidPartitionName(name) {
		return fmt.Errorf("invalid partition name %q", name)
	}
	_, err := s.Pool.Exec(ctx, fmt.Sprintf(
		`CREATE TABLE IF NOT EXISTS %s PARTITION OF ops_audit_records
		 FOR VALUES FROM ('%s') TO ('%s')`,
		name, from.UTC().Format(time.RFC3339), to.UTC().Format(time.RFC3339)))
	return err
}

func (s *PgPartitionStore) DropPartition(ctx context.Context, name string) error {
	if s == nil || s.Pool == nil {
		return fmt.Errorf("audit partition store unavailable")
	}
	if !ValidPartitionName(name) {
		return fmt.Errorf("invalid partition name %q", name)
	}
	_, err := s.Pool.Exec(ctx, fmt.Sprintf(`DROP TABLE IF EXISTS %s`, name))
	return err
}
