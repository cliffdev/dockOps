package container

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// TestDraftSavePersistsNotNullColumns verifies that PgxDraftStore.Save writes
// the NOT NULL columns node_id and image from the payload into the row.
// P0-3: the INSERT previously omitted these columns, causing every
// PUT /api/v1/drafts to fail with a NOT NULL violation.
//
// Uses the local running PostgreSQL (DOCKOPS_DB_DSN or the docker-compose
// default). Test data is tagged and cleaned up to avoid polluting the dev DB.
func TestDraftSavePersistsNotNullColumns(t *testing.T) {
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
	// Every integration package must be able to run standalone: a shared
	// DOCKOPS_DB_DSN may be a fresh database when `go test` starts packages
	// in parallel. Migrate is idempotent and now serialized across processes.
	if err := pool.Migrate(ctx); err != nil {
		t.Fatalf("migrate: %v", err)
	}

	// Clean up any leftovers from a previous run, then seed fresh.
	_, _ = pool.Exec(ctx, `DELETE FROM ops_container_drafts WHERE user_id IN (SELECT id FROM ops_users WHERE email='drafttest+p0_3@dockops.local')`)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email='drafttest+p0_3@dockops.local'`)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_nodes WHERE name='draft-node-p03'`)

	// Seed a user and a node for FK references (tagged for cleanup).
	var userID int64
	err = pool.QueryRow(ctx,
		`INSERT INTO ops_users (email, password_hash, name)
		 VALUES ('drafttest+p0_3@dockops.local', 'x', 'DraftTestP03') RETURNING id`).Scan(&userID)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	var nodeID int64
	err = pool.QueryRow(ctx,
		`INSERT INTO ops_nodes (name, host, env)
		 VALUES ('draft-node-p03', '127.0.0.1', 'dev') RETURNING id`).Scan(&nodeID)
	if err != nil {
		t.Fatalf("seed node: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_container_drafts WHERE user_id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_nodes WHERE id=$1`, nodeID)
	})

	store := &PgxDraftStore{Pool: pool}

	payload := DraftPayload{
		Name:   "test-draft",
		Image:  "nginx:1.25",
		NodeID: nodeID,
		Step:   1,
	}
	raw, _ := json.Marshal(payload)

	d, err := store.Save(ctx, userID, payload.Name, payload.Step, raw)
	if err != nil {
		t.Fatalf("Save() error = %v, want nil (P0-3: INSERT must not violate NOT NULL on node_id/image)", err)
	}
	if d.ID == 0 {
		t.Error("Save() returned draft with ID=0")
	}

	// Verify the row actually persisted node_id and image.
	var gotImage string
	var gotNodeID int64
	err = pool.QueryRow(ctx,
		`SELECT image, node_id FROM ops_container_drafts WHERE id=$1`, d.ID).
		Scan(&gotImage, &gotNodeID)
	if err != nil {
		t.Fatalf("read back draft row: %v", err)
	}
	if gotImage != "nginx:1.25" {
		t.Errorf("persisted image = %q, want %q", gotImage, "nginx:1.25")
	}
	if gotNodeID != nodeID {
		t.Errorf("persisted node_id = %d, want %d", gotNodeID, nodeID)
	}
}

// H3: saving the same (user, name, node) twice must UPSERT: same row id,
// payload/step/image updated. Previously the second save hit the UNIQUE
// constraint and returned an error, while the frontend silently deployed the
// stale first draft.
func TestDraftSaveSameNameUpserts(t *testing.T) {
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

	_, _ = pool.Exec(ctx, `DELETE FROM ops_container_drafts WHERE user_id IN (SELECT id FROM ops_users WHERE email='drafttest+h3@dockops.local')`)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email='drafttest+h3@dockops.local'`)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_nodes WHERE name='draft-node-h3'`)

	var userID, nodeID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_users (email, password_hash, name) VALUES ('drafttest+h3@dockops.local','x','DraftH3') RETURNING id`).Scan(&userID); err != nil {
		t.Fatalf("seed user: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_nodes (name, host, env) VALUES ('draft-node-h3','127.0.0.1','dev') RETURNING id`).Scan(&nodeID); err != nil {
		t.Fatalf("seed node: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_container_drafts WHERE user_id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id=$1`, userID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_nodes WHERE id=$1`, nodeID)
	})

	store := &PgxDraftStore{Pool: pool}
	first, _ := json.Marshal(DraftPayload{Name: "web", Image: "nginx:1.25", NodeID: nodeID, Step: 2})
	d1, err := store.Save(ctx, userID, "web", 2, first)
	if err != nil {
		t.Fatalf("first Save: %v", err)
	}

	second, _ := json.Marshal(DraftPayload{Name: "web", Image: "nginx:1.27", NodeID: nodeID, Step: 3, Workdir: "/app"})
	d2, err := store.Save(ctx, userID, "web", 3, second)
	if err != nil {
		t.Fatalf("second Save same name/node = %v, want UPSERT (H3)", err)
	}
	if d2.ID != d1.ID {
		t.Errorf("upsert id = %d, want original id %d", d2.ID, d1.ID)
	}
	if d2.Image != "nginx:1.27" || d2.Step != 3 {
		t.Errorf("upsert returned image=%q step=%d, want nginx:1.27/3", d2.Image, d2.Step)
	}

	var count int
	var image string
	var step int
	if err := pool.QueryRow(ctx,
		`SELECT count(*), max(image), max(step) FROM ops_container_drafts WHERE user_id=$1 AND name='web' AND node_id=$2`,
		userID, nodeID).Scan(&count, &image, &step); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if count != 1 {
		t.Errorf("rows = %d, want 1 (UPSERT must not insert duplicates)", count)
	}
	if image != "nginx:1.27" || step != 3 {
		t.Errorf("persisted image=%q step=%d, want latest payload", image, step)
	}
}

// H4 (IDOR): draft deletion must be scoped to the owning user. Deleting
// another user's draft returns ErrDraftNotFound and leaves the row intact.
func TestDraftDeleteScopedToUser(t *testing.T) {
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

	_, _ = pool.Exec(ctx, `DELETE FROM ops_container_drafts WHERE user_id IN (SELECT id FROM ops_users WHERE email LIKE 'drafttest+h4%')`)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_users WHERE email LIKE 'drafttest+h4%'`)
	_, _ = pool.Exec(ctx, `DELETE FROM ops_nodes WHERE name='draft-node-h4'`)

	var ownerID, otherID, nodeID int64
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_users (email, password_hash, name) VALUES ('drafttest+h4a@dockops.local','x','Owner') RETURNING id`).Scan(&ownerID); err != nil {
		t.Fatalf("seed owner: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_users (email, password_hash, name) VALUES ('drafttest+h4b@dockops.local','x','Other') RETURNING id`).Scan(&otherID); err != nil {
		t.Fatalf("seed other: %v", err)
	}
	if err := pool.QueryRow(ctx,
		`INSERT INTO ops_nodes (name, host, env) VALUES ('draft-node-h4','127.0.0.1','dev') RETURNING id`).Scan(&nodeID); err != nil {
		t.Fatalf("seed node: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_container_drafts WHERE user_id=$1`, ownerID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_users WHERE id IN ($1,$2)`, ownerID, otherID)
		_, _ = pool.Exec(context.Background(), `DELETE FROM ops_nodes WHERE id=$1`, nodeID)
	})

	store := &PgxDraftStore{Pool: pool}
	raw, _ := json.Marshal(DraftPayload{Name: "owned", Image: "nginx:1.25", NodeID: nodeID, Step: 1})
	d, err := store.Save(ctx, ownerID, "owned", 1, raw)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}

	if err := store.Delete(ctx, d.ID, otherID); !errors.Is(err, ErrDraftNotFound) {
		t.Fatalf("other user's delete = %v, want ErrDraftNotFound (H4)", err)
	}
	var count int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM ops_container_drafts WHERE id=$1`, d.ID).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 1 {
		t.Fatal("owner's draft must survive another user's delete attempt")
	}

	if err := store.Delete(ctx, d.ID, ownerID); err != nil {
		t.Fatalf("owner delete = %v, want nil", err)
	}
}
