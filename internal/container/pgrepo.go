package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cliffdev/dockops/internal/db"
	"github.com/jackc/pgx/v5"
)

// PgxDraftStore implements DraftStore over db.Pool (pgxpool).
type PgxDraftStore struct {
	Pool *db.Pool
}

// Compile-time assertion.
var _ DraftStore = (*PgxDraftStore)(nil)

func (s *PgxDraftStore) Save(ctx context.Context, userID int64, name string, step int, payload json.RawMessage) (*Draft, error) {
	var partial struct {
		NodeID int64  `json:"node_id"`
		Image  string `json:"image"`
	}
	_ = json.Unmarshal(payload, &partial)
	d := &Draft{Name: name, NodeID: partial.NodeID, Image: partial.Image, Step: step, Payload: payload, CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC()}
	// H3: same (user,name,node) must update the existing draft — a plain
	// INSERT hit the UNIQUE constraint and the UI silently deployed the old
	// configuration.
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO ops_container_drafts (user_id, name, node_id, image, step, payload, created_at, updated_at)
		 VALUES ($1,$2,$3,$4,$5,$6,$7,$8)
		 ON CONFLICT (user_id, name, node_id) DO UPDATE
		 SET image=EXCLUDED.image, step=EXCLUDED.step, payload=EXCLUDED.payload, updated_at=EXCLUDED.updated_at
		 RETURNING id, created_at, updated_at`,
		userID, name, partial.NodeID, partial.Image, step, payload, d.CreatedAt, d.UpdatedAt,
	).Scan(&d.ID, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		return nil, fmt.Errorf("save draft: %w", err)
	}
	d.UserID = userID
	return d, nil
}

func (s *PgxDraftStore) Get(ctx context.Context, id int64) (*Draft, error) {
	d := &Draft{}
	var payload []byte
	err := s.Pool.QueryRow(ctx,
		`SELECT id, user_id, name, node_id, image, step, payload, created_at, updated_at
		 FROM ops_container_drafts WHERE id=$1`, id,
	).Scan(&d.ID, &d.UserID, &d.Name, &d.NodeID, &d.Image, &d.Step, &payload, &d.CreatedAt, &d.UpdatedAt)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, ErrDraftNotFound
		}
		return nil, err
	}
	d.Payload = payload
	return d, nil
}

func (s *PgxDraftStore) GetByUser(ctx context.Context, userID int64) ([]*Draft, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, user_id, name, node_id, image, step, payload, created_at, updated_at
		 FROM ops_container_drafts WHERE user_id=$1 ORDER BY updated_at DESC`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Draft
	for rows.Next() {
		d := &Draft{}
		var payload []byte
		if err := rows.Scan(&d.ID, &d.UserID, &d.Name, &d.NodeID, &d.Image, &d.Step, &payload, &d.CreatedAt, &d.UpdatedAt); err != nil {
			return nil, err
		}
		d.Payload = payload
		out = append(out, d)
	}
	return out, nil
}

func (s *PgxDraftStore) Delete(ctx context.Context, id, userID int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM ops_container_drafts WHERE id=$1 AND user_id=$2`, id, userID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrDraftNotFound
	}
	return nil
}
