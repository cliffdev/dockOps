package audit

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// inetValue must hand PostgreSQL an inet-acceptable value: valid IPs pass
// (including IPv6 without brackets), garbage becomes NULL instead of
// failing the whole INSERT (SQLSTATE 22P02).
func TestInetValueNormalizesIPs(t *testing.T) {
	cases := []struct {
		in   string
		want any
	}{
		{"", nil},
		{"  ", nil},
		{"127.0.0.1", "127.0.0.1"},
		{"::1", "::1"},
		{"2001:db8::1", "2001:db8::1"},
		{"[::1]", nil}, // brackets are not valid inet syntax
		{"not-an-ip", nil},
		{"1.2.3.4.5", nil},
	}
	for _, c := range cases {
		if got := inetValue(c.in); got != c.want {
			t.Errorf("inetValue(%q) = %v, want %v", c.in, got, c.want)
		}
	}
}

// H9: params and duration must actually land in ops_audit_records (jsonb).
func TestPgWriterPersistsParamsAndDuration(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		dsn = "postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Skipf("local PG unavailable, skipping: %v", err)
	}
	defer pool.Close()
	// Standalone execution: a fresh shared DB has no tables until Migrate runs.
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	writer := &PgWriter{Pool: pool}
	rec := AuditRecord{
		OccurredAt: time.Now(),
		UserID:     42,
		ActorName:  "audit-test",
		ObjectType: "容器",
		Action:     "start 容器 audit-h9",
		Result:     "success",
		Params:     json.RawMessage(`{"action":"start","id":"audit-h9"}`),
		ClientIP:   "127.0.0.1",
		DurationMs: 42,
	}
	if err := writer.Write(ctx, rec); err != nil {
		t.Fatalf("Write() error = %v", err)
	}

	var (
		userID   int64
		actor    string
		action   string
		params   []byte
		duration int64
	)
	err = pool.QueryRow(ctx,
		`SELECT user_id, actor_name, action, params, duration_ms
		 FROM ops_audit_records
		 WHERE action='start 容器 audit-h9' ORDER BY occurred_at DESC LIMIT 1`).
		Scan(&userID, &actor, &action, &params, &duration)
	if err != nil {
		t.Fatalf("read back audit record: %v", err)
	}
	if userID != 42 || actor != "audit-test" || duration != 42 {
		t.Errorf("record = uid %d actor %q duration %d", userID, actor, duration)
	}
	var gotParams map[string]any
	if err := json.Unmarshal(params, &gotParams); err != nil {
		t.Fatalf("params not valid JSON: %v", err)
	}
	if gotParams["action"] != "start" || gotParams["id"] != "audit-h9" {
		t.Errorf("params = %v, want persisted request params", gotParams)
	}

	var id int64
	if err := pool.QueryRow(ctx,
		`SELECT id FROM ops_audit_records WHERE action='start 容器 audit-h9' ORDER BY occurred_at DESC LIMIT 1`).Scan(&id); err == nil {
		_, _ = pool.Exec(ctx, `DELETE FROM ops_audit_records WHERE id=$1`, id)
	}
}

// An IPv6 client must not fail the whole INSERT — the inet column accepts
// bare "::1" (the original 22P02 bug made every record from an IPv6 peer drop).
func TestPgWriterPersistsIPv6ClientIP(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping integration test in -short mode")
	}
	dsn := os.Getenv("DOCKOPS_DB_DSN")
	if dsn == "" {
		dsn = "postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	pool, err := db.New(ctx, dsn)
	if err != nil {
		t.Skipf("local PG unavailable, skipping: %v", err)
	}
	defer pool.Close()
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	writer := &PgWriter{Pool: pool}
	rec := AuditRecord{
		OccurredAt: time.Now(),
		UserID:     43,
		ActorName:  "audit-ipv6",
		ObjectType: "节点",
		Action:     "测试 节点 audit-ipv6",
		Result:     "success",
		ClientIP:   "::1",
	}
	if err := writer.Write(ctx, rec); err != nil {
		t.Fatalf("IPv6 Write() error = %v", err)
	}

	var ip string
	err = pool.QueryRow(ctx,
		`SELECT host(client_ip)::text FROM ops_audit_records
		  WHERE action='测试 节点 audit-ipv6' ORDER BY occurred_at DESC LIMIT 1`).Scan(&ip)
	if err != nil {
		t.Fatalf("read back IPv6 audit record: %v", err)
	}
	if ip != "::1" {
		t.Errorf("client_ip = %q, want ::1", ip)
	}

	var id int64
	if err := pool.QueryRow(ctx,
		`SELECT id FROM ops_audit_records WHERE action='测试 节点 audit-ipv6' ORDER BY occurred_at DESC LIMIT 1`).Scan(&id); err == nil {
		_, _ = pool.Exec(ctx, `DELETE FROM ops_audit_records WHERE id=$1`, id)
	}
}
