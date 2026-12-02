package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/cliffdev/dockops/internal/db"
)

// Filter mirrors GET /api/v1/audit query parameters (four-dimension filtering).
type Filter struct {
	From    time.Time
	To      time.Time
	User    string // actor_name ILIKE
	Type    string // object_type exact
	Result  string // success | error
	Page    int
	PerPage int
}

// Repo is the read side of the audit domain (P3 full query).
type Repo interface {
	List(ctx context.Context, f Filter) (items []Record, total int, err error)
}

// StatsRepo is an optional capability of Repo: full-filter result counts.
// Handlers must type-assert instead of extending Repo so that lightweight
// fakes in tests keep compiling (M26).
type StatsRepo interface {
	ResultCounts(ctx context.Context, f Filter) (success, total int, err error)
}

// Record is one audit row as returned by the API.
type Record struct {
	ID         int64     `json:"id"`
	OccurredAt time.Time `json:"occurred_at"`
	ActorName  string    `json:"actor_name,omitempty"`
	NodeName   string    `json:"node_name,omitempty"`
	ObjectType string    `json:"object_type,omitempty"`
	Action     string    `json:"action,omitempty"`
	Result     string    `json:"result"`
	Params     any       `json:"params,omitempty"`
	ClientIP   string    `json:"client_ip,omitempty"`
	DurationMs *int64    `json:"duration_ms,omitempty"`
}

// PgRepo implements Repo over pgx (reads on the partitioned table route to
// the monthly partition automatically).
type PgRepo struct {
	Pool *db.Pool
}

// Compile-time assertion.
var _ Repo = (*PgRepo)(nil)

// List returns filtered, paginated audit records.
func (r *PgRepo) List(ctx context.Context, f Filter) ([]Record, int, error) {
	if r == nil || r.Pool == nil {
		return []Record{}, 0, nil
	}
	where, args := auditWhere(f, true)

	var total int
	if err := r.Pool.QueryRow(ctx, "SELECT count(*) FROM ops_audit_records"+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return []Record{}, 0, nil
	}

	perPage := f.PerPage
	if perPage <= 0 || perPage > 100 {
		perPage = 20
	}
	// Negative page signals "export all" — no LIMIT/OFFSET.
	if f.Page < 0 {
		q := "SELECT id, occurred_at, actor_name, node_name, object_type, action, result, params, host(client_ip)::text, duration_ms" +
			" FROM ops_audit_records" + where +
			" ORDER BY occurred_at DESC"
		rows, err := r.Pool.Query(ctx, q, args...)
		if err != nil {
			return nil, 0, err
		}
		defer rows.Close()
		var out []Record
		for rows.Next() {
			var rec Record
			if err := rows.Scan(&rec.ID, &rec.OccurredAt, &rec.ActorName, &rec.NodeName, &rec.ObjectType, &rec.Action, &rec.Result, &rec.Params, &rec.ClientIP, &rec.DurationMs); err != nil {
				return nil, 0, err
			}
			out = append(out, rec)
		}
		return out, total, nil
	}
	page := f.Page
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * perPage

	args = append(args, perPage, offset)
	q := "SELECT id, occurred_at, actor_name, node_name, object_type, action, result, params, host(client_ip)::text, duration_ms" +
		" FROM ops_audit_records" + where +
		fmt.Sprintf(" ORDER BY occurred_at DESC LIMIT $%d OFFSET $%d", len(args)-1, len(args))
	rows, err := r.Pool.Query(ctx, q, args...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()

	out := make([]Record, 0, perPage)
	for rows.Next() {
		var rec Record
		var params []byte
		var clientIP *string
		var actor, node, otype, action, result *string
		var dur *int64
		if err := rows.Scan(&rec.ID, &rec.OccurredAt, &actor, &node, &otype, &action, &result, &params, &clientIP, &dur); err != nil {
			return nil, 0, err
		}
		rec.ActorName = strOrEmpty(actor)
		rec.NodeName = strOrEmpty(node)
		rec.ObjectType = strOrEmpty(otype)
		rec.Action = strOrEmpty(action)
		rec.Result = strOrEmpty(result)
		if clientIP != nil {
			rec.ClientIP = *clientIP
		}
		rec.DurationMs = dur
		if len(params) > 0 && string(params) != "null" {
			rec.Params = json.RawMessage(params)
		}
		out = append(out, rec)
	}
	return out, total, rows.Err()
}

func strOrEmpty(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// auditWhere 构造过滤条件。includeResult=false 时忽略 f.Result，
// 供成功率统计使用（否则筛选“失败”时成功率恒为 0）。
func auditWhere(f Filter, includeResult bool) (string, []any) {
	where := " WHERE 1=1"
	args := []any{}
	next := func(cond string, val any) {
		args = append(args, val)
		where += fmt.Sprintf(" AND %s $%d", cond, len(args))
	}
	if !f.From.IsZero() {
		next("occurred_at >=", f.From)
	}
	if !f.To.IsZero() {
		next("occurred_at <=", f.To)
	}
	if f.User != "" {
		next("actor_name ILIKE", "%"+f.User+"%")
	}
	if f.Type != "" {
		next("object_type =", f.Type)
	}
	if includeResult && f.Result != "" {
		next("result =", f.Result)
	}
	return where, args
}

// ResultCounts 统计筛选条件下的全量成功数与总数（M26）。
func (r *PgRepo) ResultCounts(ctx context.Context, f Filter) (int, int, error) {
	if r == nil || r.Pool == nil {
		return 0, 0, nil
	}
	where, args := auditWhere(f, false)
	var success, total int
	err := r.Pool.QueryRow(ctx,
		"SELECT count(*) FILTER (WHERE result='success'), count(*) FROM ops_audit_records"+where,
		args...).Scan(&success, &total)
	return success, total, err
}
