package audit

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// PartitionSpec describes one monthly audit partition to create.
type PartitionSpec struct {
	Name string
	From time.Time
	To   time.Time
}

// PartitionPlan is the pure planning result: partitions to create (current
// month + ahead months) and stale partitions to drop (older than retention).
type PartitionPlanResult struct {
	Create []PartitionSpec
	Drop   []string
}

// PartitionName returns the deterministic monthly partition name.
func PartitionName(month time.Time) string {
	return fmt.Sprintf("ops_audit_records_%s", month.Format("2006_01"))
}

// PartitionPlan computes the next migration step. It is pure so the rolling
// window can be verified without a database.
func PartitionPlan(now time.Time, retention time.Duration, aheadMonths int) PartitionPlanResult {
	var out PartitionPlanResult
	current := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, time.UTC)

	// Rolling forward: always ensure the current month and the next N months.
	// CREATE TABLE IF NOT EXISTS makes re-running harmless.
	if aheadMonths < 0 {
		aheadMonths = 0
	}
	for i := 0; i <= aheadMonths; i++ {
		from := current.AddDate(0, i, 0)
		to := from.AddDate(0, 1, 0)
		out.Create = append(out.Create, PartitionSpec{
			Name: PartitionName(from), From: from, To: to,
		})
	}

	// Retention: a partition can be dropped once its entire range is older
	// than the cutoff. Scan back from the month before the current one.
	cutoff := now.Add(-retention)
	for i := 1; i < 48; i++ { // at most 4 years of look-back
		from := current.AddDate(0, -i, 0)
		to := from.AddDate(0, 1, 0)
		// Recent partitions are partially/fully inside the window; keep
		// scanning further back for fully-expired ones.
		if !to.Before(cutoff) {
			continue
		}
		out.Drop = append(out.Drop, PartitionName(from))
	}
	return out
}

// PartitionStore abstracts the DDL needed by RetentionService so the plan is
// testable. PgPartitionStore is the production implementation.
type PartitionStore interface {
	EnsurePartition(ctx context.Context, name string, from, to time.Time) error
	DropPartition(ctx context.Context, name string) error
}

// RetentionService keeps audit partitions rolling: new months pre-created,
// fully-expired months dropped (180-day retention). PgAuditWriter/app roles
// have no UPDATE/DELETE on the parent, so dropping partitions is the only
// deletion path and is restricted to the migrator account.
type RetentionService struct {
	store     PartitionStore
	retention time.Duration
	ahead     int
}

func NewRetentionService(store PartitionStore, retention time.Duration, ahead int) *RetentionService {
	return &RetentionService{store: store, retention: retention, ahead: ahead}
}

// Run executes the retention plan at the current time.
func (s *RetentionService) Run(ctx context.Context) error {
	return s.RunAt(ctx, time.Now())
}

// RunAt executes the plan at a supplied time (tests / deterministic scheduling).
func (s *RetentionService) RunAt(ctx context.Context, now time.Time) error {
	plan := PartitionPlan(now, s.retention, s.ahead)
	for _, spec := range plan.Create {
		if err := s.store.EnsurePartition(ctx, spec.Name, spec.From, spec.To); err != nil {
			return fmt.Errorf("ensure partition %s: %w", spec.Name, err)
		}
	}
	for _, name := range plan.Drop {
		if err := s.store.DropPartition(ctx, name); err != nil {
			return fmt.Errorf("drop partition %s: %w", name, err)
		}
	}
	return nil
}

// EscapeCSVField neutralizes spreadsheet formula injection: a cell starting
// with =, +, -, @, tab or CR is prefixed with a single quote so Excel/Sheets
// treat it as text. JSON params (starting with '{') are unaffected.
func EscapeCSVField(v string) string {
	if v == "" {
		return v
	}
	first := v[0]
	if first == '=' || first == '+' || first == '-' || first == '@' || first == '\t' || first == '\r' {
		return "'" + v
	}
	return v
}

// EscapeCSVFields escapes every cell in a CSV row.
func EscapeCSVFields(row []string) []string {
	out := make([]string, len(row))
	for i, v := range row {
		out[i] = EscapeCSVField(v)
	}
	return out
}

// StartRetentionLoop runs the retention task periodically until ctx is done.
// Failures are logged by the caller-provided logger; they never stop the loop.
func StartRetentionLoop(ctx context.Context, svc *RetentionService, interval time.Duration, logf func(format string, args ...any)) {
	if interval <= 0 {
		interval = 24 * time.Hour
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	// Run once on startup so a then-stale cluster is repaired immediately.
	if err := svc.Run(ctx); err != nil && logf != nil {
		logf("audit retention run failed: %v", err)
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := svc.Run(ctx); err != nil && logf != nil {
				logf("audit retention run failed: %v", err)
			}
		}
	}
}

// ValidPartitionName guards DDL against injection: only the deterministic
// ops_audit_records_YYYY_MM form is accepted for drops.
func ValidPartitionName(name string) bool {
	if !strings.HasPrefix(name, "ops_audit_records_") {
		return false
	}
	suffix := strings.TrimPrefix(name, "ops_audit_records_")
	if len(suffix) != 7 || suffix[4] != '_' {
		return false
	}
	for i, c := range suffix {
		if i == 4 {
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}
