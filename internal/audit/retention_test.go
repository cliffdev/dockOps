package audit

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestPartitionPlan(t *testing.T) {
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	plan := PartitionPlan(now, 180*24*time.Hour, 3)

	// Must always create the current month plus the next 3 ahead months.
	if len(plan.Create) != 4 {
		t.Fatalf("create count = %d, want 4: %+v", len(plan.Create), plan.Create)
	}
	first := plan.Create[0]
	if first.Name != "ops_audit_records_2026_12" {
		t.Fatalf("first partition = %s", first.Name)
	}
	last := plan.Create[len(plan.Create)-1]
	if last.Name != "ops_audit_records_2027_03" {
		t.Fatalf("last partition = %s", last.Name)
	}

	// Retention: drop partitions whose upper bound ended before now-180d.
	// now-180d = 2026-06-18; so 2026_05 and older should be dropped.
	found := false
	for _, name := range plan.Drop {
		if name == "ops_audit_records_2026_05" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected 2026_05 in drop list: %v", plan.Drop)
	}
	for _, name := range plan.Drop {
		if name == "ops_audit_records_2026_06" {
			t.Fatalf("2026_06 must be kept (partially within retention): %v", plan.Drop)
		}
	}
}

// fakePartitionStore records Ensure/Drop calls.
type fakePartitionStore struct {
	ensured []string
	dropped []string
	fail    error
}

func (f *fakePartitionStore) EnsurePartition(ctx context.Context, name string, from, to time.Time) error {
	if f.fail != nil {
		return f.fail
	}
	f.ensured = append(f.ensured, name)
	return nil
}
func (f *fakePartitionStore) DropPartition(ctx context.Context, name string) error {
	if f.fail != nil {
		return f.fail
	}
	f.dropped = append(f.dropped, name)
	return nil
}

func TestRetentionServiceEnsureAndPrune(t *testing.T) {
	store := &fakePartitionStore{}
	svc := NewRetentionService(store, 180*24*time.Hour, 3)
	now := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	if err := svc.RunAt(context.Background(), now); err != nil {
		t.Fatal(err)
	}
	if len(store.ensured) != 4 || len(store.dropped) == 0 {
		t.Fatalf("ensured=%v dropped=%v", store.ensured, store.dropped)
	}
}

func TestRetentionServiceIsIdempotentAcrossRuns(t *testing.T) {
	store := &fakePartitionStore{}
	svc := NewRetentionService(store, 180*24*time.Hour, 3)
	ctx := context.Background()
	dec := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	_ = svc.RunAt(ctx, dec)
	firstEnsured := len(store.ensured)
	// Next month: create rolls forward by one, drop list grows by one.
	_ = svc.RunAt(ctx, dec.AddDate(0, 1, 0))
	if len(store.ensured) <= firstEnsured {
		t.Fatal("next-month run must create a new future partition")
	}
}

func TestCSVFormulaEscaping(t *testing.T) {
	cases := map[string]string{
		"=SUM(A1:A9)": "'=SUM(A1:A9)",
		"+cmd|calc":   "'+cmd|calc",
		"-1+1":        "'-1+1",
		"@import":     "'@import",
		"normal text": "normal text",
		"=2\t@x":      "'=2\t@x",
		"":            "",
	}
	for in, want := range cases {
		if got := EscapeCSVField(in); got != want {
			t.Errorf("EscapeCSVField(%q) = %q, want %q", in, got, want)
		}
	}
	// Escape must not corrupt JSON params: a leading quote is prepended only.
	jsonish := `{"a":"=x"}`
	if got := EscapeCSVField(jsonish); !strings.HasSuffix(got, jsonish) {
		t.Errorf("json escaping changed content: %q", got)
	}
}

func TestRetentionPartitionNameFormat(t *testing.T) {
	name := PartitionName(time.Date(2026, 1, 5, 0, 0, 0, 0, time.UTC))
	if name != "ops_audit_records_2026_01" {
		t.Fatalf("name = %s", name)
	}
	if !strings.HasPrefix(fmt.Sprintf("%s", name), "ops_audit_records_") {
		t.Fatal("bad prefix")
	}
}

func TestValidPartitionName(t *testing.T) {
	good := []string{"ops_audit_records_2026_12", "ops_audit_records_2027_01"}
	bad := []string{
		"ops_audit_records_2026_12; DROP TABLE ops_users",
		"ops_audit_records_2026_1",
		"ops_audit_records_2026_ab",
		"ops_users",
		"",
	}
	for _, n := range good {
		if !ValidPartitionName(n) {
			t.Errorf("valid name rejected: %q", n)
		}
	}
	for _, n := range bad {
		if ValidPartitionName(n) {
			t.Errorf("invalid name accepted: %q", n)
		}
	}
}
