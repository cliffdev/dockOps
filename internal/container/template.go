package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// 阶段十七 P1-3：容器配置模板（全局共享，单容器，不涉及编排）。

// Template is a saved container configuration (DraftPayload-compatible).
type Template struct {
	ID        int64           `json:"id"`
	Name      string          `json:"name"`
	Payload   json.RawMessage `json:"payload"`
	CreatedBy int64           `json:"created_by,omitempty"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// ErrTemplateNotFound is returned when a template id does not exist.
var ErrTemplateNotFound = errors.New("template not found")

// TemplateStore persists container templates.
type TemplateStore interface {
	List(ctx context.Context) ([]*Template, error)
	Save(ctx context.Context, name string, payload json.RawMessage, userID int64) (*Template, error)
	Delete(ctx context.Context, id int64) error
}

// PgTemplateStore implements TemplateStore over ops_container_templates.
type PgTemplateStore struct {
	Pool *db.Pool
}

// Compile-time assertion.
var _ TemplateStore = (*PgTemplateStore)(nil)

// List returns all templates (newest first).
func (s *PgTemplateStore) List(ctx context.Context) ([]*Template, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT id, name, payload, COALESCE(created_by,0), created_at, updated_at
		   FROM ops_container_templates ORDER BY updated_at DESC, id DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Template{}
	for rows.Next() {
		t := &Template{}
		var raw []byte
		if err := rows.Scan(&t.ID, &t.Name, &raw, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt); err != nil {
			return nil, err
		}
		t.Payload = json.RawMessage(raw)
		out = append(out, t)
	}
	return out, rows.Err()
}

// Save upserts a template by name (same name refreshes the payload).
func (s *PgTemplateStore) Save(ctx context.Context, name string, payload json.RawMessage, userID int64) (*Template, error) {
	name = strings.TrimSpace(name)
	if len(name) < 2 || len(name) > 64 {
		return nil, fmt.Errorf("模板名长度必须为 2-64 个字符")
	}
	if len(payload) == 0 || !json.Valid(payload) {
		return nil, fmt.Errorf("模板配置必须是合法 JSON")
	}
	// 结构校验：与草稿同构，至少要求 image 非空，避免存入不可用模板。
	p, err := ParsePayload(payload)
	if err != nil || strings.TrimSpace(p.Image) == "" {
		return nil, fmt.Errorf("模板配置缺少镜像（image）")
	}
	t := &Template{Name: name, Payload: payload, CreatedBy: userID}
	// 0 视为匿名（外键列可空）：测试/系统动作不带创建者。
	var createdBy any
	if userID > 0 {
		createdBy = userID
	}
	err = s.Pool.QueryRow(ctx,
		`INSERT INTO ops_container_templates (name, payload, created_by)
		 VALUES ($1,$2,$3)
		 ON CONFLICT (name) DO UPDATE
		   SET payload = EXCLUDED.payload, updated_at = now()
		 RETURNING id, COALESCE(created_by,0), created_at, updated_at`,
		name, []byte(payload), createdBy,
	).Scan(&t.ID, &t.CreatedBy, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return t, nil
}

// Delete removes one template.
func (s *PgTemplateStore) Delete(ctx context.Context, id int64) error {
	tag, err := s.Pool.Exec(ctx, `DELETE FROM ops_container_templates WHERE id=$1`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrTemplateNotFound
	}
	return nil
}
