package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/cliffdev/dockops/internal/db"
	"github.com/jackc/pgx/v5"
)

// PgxNodeRepo implements NodeRepo over db.Pool (pgxpool).
type PgxNodeRepo struct {
	Pool *db.Pool
}

// Compile-time assertion against the interface.
var _ NodeRepo = (*PgxNodeRepo)(nil)

func (r *PgxNodeRepo) Create(ctx context.Context, n *Node) error {
	labels := labelsJSON(n.Labels)
	return r.Pool.QueryRow(ctx,
		`INSERT INTO ops_nodes (name, env, role_tag, status, note, labels)
		 VALUES ($1,$2,$3,'offline',$4,$5) RETURNING id`,
		n.Name, n.Env, n.RoleTag, n.Note, labels,
	).Scan(&n.ID)
}

// labelsJSON 序列化标签数组；nil 视为空数组（列 NOT NULL）。
func labelsJSON(labels []string) []byte {
	if labels == nil {
		labels = []string{}
	}
	raw, _ := json.Marshal(labels)
	return raw
}

// parseLabels 反序列化 labels 列（容错：坏 JSON 视为空数组）。
func parseLabels(raw []byte) []string {
	out := []string{}
	if len(raw) > 0 {
		_ = json.Unmarshal(raw, &out)
	}
	if out == nil {
		out = []string{}
	}
	return out
}

func (r *PgxNodeRepo) GetByID(ctx context.Context, id int64) (*Node, error) {
	n := &Node{}
	var lastHB *time.Time
	var factsAt *time.Time
	var labelsRaw []byte
	err := r.Pool.QueryRow(ctx,
		`SELECT id, name, COALESCE(host,''), env, COALESCE(role_tag,''), status, COALESCE(note,''), created_at, last_heartbeat_at,
		        COALESCE(docker_version,''), COALESCE(os_name,''), cpu_cores, mem_total, facts_updated_at, labels
		 FROM ops_nodes WHERE id=$1`, id,
	).Scan(&n.ID, &n.Name, &n.Host, &n.Env, &n.RoleTag, &n.Status, &n.Note, &n.CreatedAt, &lastHB,
		&n.DockerVersion, &n.OSName, &n.CPUCores, &n.MemTotal, &factsAt, &labelsRaw)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return nil, ErrNodeNotFound
		}
		return nil, err
	}
	n.LastHBAt = lastHB
	n.FactsUpdatedAt = factsAt
	n.Labels = parseLabels(labelsRaw)
	return n, nil
}

func (r *PgxNodeRepo) GetByName(ctx context.Context, name string) (*Node, error) {
	n := &Node{}
	err := r.Pool.QueryRow(ctx, `SELECT id FROM ops_nodes WHERE name=$1`, name).Scan(&n.ID)
	if err != nil {
		return nil, nil
	}
	return n, nil
}

func (r *PgxNodeRepo) List(ctx context.Context, env, keyword string) ([]*Node, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT id, name, COALESCE(host,''), env, COALESCE(role_tag,''), status, COALESCE(note,''), created_at, last_heartbeat_at,
		        COALESCE(docker_version,''), COALESCE(os_name,''), cpu_cores, mem_total, facts_updated_at, labels
		 FROM ops_nodes WHERE ($1='' OR env=$1) AND ($2='' OR name ILIKE '%'||$2||'%' OR COALESCE(host,'') ILIKE '%'||$2||'%')
		 ORDER BY created_at DESC`, env, keyword)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*Node{}
	for rows.Next() {
		n := &Node{}
		var lastHB *time.Time
		var factsAt *time.Time
		var labelsRaw []byte
		if err := rows.Scan(&n.ID, &n.Name, &n.Host, &n.Env, &n.RoleTag, &n.Status, &n.Note, &n.CreatedAt, &lastHB,
			&n.DockerVersion, &n.OSName, &n.CPUCores, &n.MemTotal, &factsAt, &labelsRaw); err != nil {
			return nil, err
		}
		n.LastHBAt = lastHB
		n.FactsUpdatedAt = factsAt
		n.Labels = parseLabels(labelsRaw)
		out = append(out, n)
	}
	return out, rows.Err()
}

func (r *PgxNodeRepo) Update(ctx context.Context, n *Node) error {
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_nodes SET name=$2, env=$3, role_tag=$4, note=$5, labels=$6 WHERE id=$1`,
		n.ID, n.Name, n.Env, n.RoleTag, n.Note, labelsJSON(n.Labels))
	if err != nil {
		return fmt.Errorf("update node: %w", err)
	}
	return nil
}

func (r *PgxNodeRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.Pool.Exec(ctx, `DELETE FROM ops_nodes WHERE id=$1`, id)
	return err
}

// SaveHost stores the agent-reported host address list (display only). The
// conditional WHERE keeps the 15s metric report from writing an unchanged
// value on every tick.
func (r *PgxNodeRepo) SaveHost(ctx context.Context, id int64, host string) error {
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_nodes SET host=$2 WHERE id=$1 AND COALESCE(host,'') <> $2`, id, host)
	return err
}

// SaveAgentToken stores the per-node agent Bearer token (P0-7).
func (r *PgxNodeRepo) SaveAgentToken(ctx context.Context, id int64, token string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE ops_nodes SET agent_token=$1 WHERE id=$2`, token, id)
	return err
}

// SaveFacts stores the engine specification snapshot collected from the node.
func (r *PgxNodeRepo) SaveFacts(ctx context.Context, id int64, f Facts) error {
	tag, err := r.Pool.Exec(ctx,
		`UPDATE ops_nodes SET docker_version=$2, os_name=$3, cpu_cores=$4, mem_total=$5, facts_updated_at=now() WHERE id=$1`,
		id, f.DockerVersion, f.OSName, f.CPUCores, f.MemTotal)
	if err != nil {
		return fmt.Errorf("save node facts: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNodeNotFound
	}
	return nil
}

// NodeIDsNeedingFacts returns nodes whose snapshot is missing or older than
// staleBefore (background refresh loop).
func (r *PgxNodeRepo) NodeIDsNeedingFacts(ctx context.Context, staleBefore time.Time) ([]int64, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT id FROM ops_nodes WHERE facts_updated_at IS NULL OR facts_updated_at < $1 ORDER BY id`, staleBefore)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Heartbeat marks a node online and records the heartbeat time (H1).
func (r *PgxNodeRepo) Heartbeat(ctx context.Context, id int64, at time.Time) error {
	tag, err := r.Pool.Exec(ctx,
		`UPDATE ops_nodes SET status='online', last_heartbeat_at=$2 WHERE id=$1`, id, at)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNodeNotFound
	}
	return nil
}

// MarkOffline flips one node's status to offline (H1).
func (r *PgxNodeRepo) MarkOffline(ctx context.Context, id int64) error {
	_, err := r.Pool.Exec(ctx, `UPDATE ops_nodes SET status='offline' WHERE id=$1`, id)
	return err
}

// MarkOfflineStale flips every online node without a heartbeat newer than
// the cutoff to offline and reports how many rows changed (H1 offline scan).
func (r *PgxNodeRepo) MarkOfflineStale(ctx context.Context, before time.Time) (int64, error) {
	tag, err := r.Pool.Exec(ctx,
		`UPDATE ops_nodes SET status='offline'
		 WHERE status='online' AND (last_heartbeat_at IS NULL OR last_heartbeat_at < $1)`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// AgentToken returns the stored agent token for a node.
func (r *PgxNodeRepo) AgentToken(ctx context.Context, id int64) (string, error) {
	var token *string
	err := r.Pool.QueryRow(ctx, `SELECT agent_token FROM ops_nodes WHERE id=$1`, id).Scan(&token)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) || err.Error() == "no rows in result set" {
			return "", ErrNodeNotFound
		}
		return "", err
	}
	if token == nil {
		return "", nil // node onboarded before agent tokens existed
	}
	return *token, nil
}
