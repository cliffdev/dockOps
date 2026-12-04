package server

import (
	"context"
	"fmt"
	"time"

	"github.com/cliffdev/dockops/internal/db"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/notify"
	"github.com/cliffdev/dockops/internal/user"
)

// ─── user repo (pgx) ───────────────────────────────────────

// serverPgxUserRepo implements user.UserRepo over pgxpool.
type serverPgxUserRepo struct {
	Pool *db.Pool
}

func (r *serverPgxUserRepo) Create(ctx context.Context, name, email, passwordHash string, roleID int64) (int64, error) {
	var id int64
	err := r.Pool.QueryRow(ctx,
		`INSERT INTO ops_users (name, email, password_hash, role_id)
		 VALUES ($1,$2,$3, COALESCE(NULLIF($4,0),(SELECT id FROM ops_roles WHERE name='只读访客'))) RETURNING id`,
		name, email, passwordHash, roleID).Scan(&id)
	if err != nil {
		if user.IsDuplicate(err) {
			return 0, user.ErrEmailExists
		}
		return 0, fmt.Errorf("create user: %w", err)
	}
	return id, nil
}

func (r *serverPgxUserRepo) GetByEmail(ctx context.Context, email string) (*user.User, []byte, error) {
	u := &user.User{}
	var totpSecret []byte
	var pwHash string
	var createdAt *time.Time
	err := r.Pool.QueryRow(ctx,
		`SELECT u.id, u.name, u.email, u.password_hash, u.totp_secret, u.enabled, u.role_id,
		        COALESCE(r.name,'只读访客'), COALESCE(r.code,''), u.created_at
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id WHERE u.email=$1`,
		email).Scan(&u.ID, &u.Name, &u.Email, &pwHash, &totpSecret, &u.Enabled, &u.RoleID, &u.Role, &u.RoleCode, &createdAt)
	if err != nil {
		return nil, nil, user.ErrUserNotFound
	}
	if createdAt != nil {
		u.CreatedAt = stringPtr(*createdAt)
	}
	return u, []byte(pwHash), nil
}

func (r *serverPgxUserRepo) GetByID(ctx context.Context, id int64) (*user.User, []byte, error) {
	u := &user.User{}
	var totpSecret []byte
	var pwHash string
	var createdAt *time.Time
	err := r.Pool.QueryRow(ctx,
		`SELECT u.id, u.name, u.email, u.password_hash, u.totp_secret, u.enabled, u.role_id,
		        COALESCE(r.name,'只读访客'), COALESCE(r.code,''), u.created_at
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id WHERE u.id=$1`,
		id).Scan(&u.ID, &u.Name, &u.Email, &pwHash, &totpSecret, &u.Enabled, &u.RoleID, &u.Role, &u.RoleCode, &createdAt)
	if err != nil {
		return nil, nil, user.ErrUserNotFound
	}
	if createdAt != nil {
		u.CreatedAt = stringPtr(*createdAt)
	}
	// 第二返回值是 bcrypt 密码哈希（与 GetByEmail 一致；TOTP 密文留在内部使用）。
	return u, []byte(pwHash), nil
}

func (r *serverPgxUserRepo) List(ctx context.Context) ([]*user.User, error) {
	rows, err := r.Pool.Query(ctx,
		`SELECT u.id, u.name, u.email, u.role_id, COALESCE(r.name,''), COALESCE(r.code,''), u.enabled, u.created_at
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id ORDER BY u.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*user.User
	for rows.Next() {
		u := &user.User{}
		var createdAt *time.Time
		if err := rows.Scan(&u.ID, &u.Name, &u.Email, &u.RoleID, &u.Role, &u.RoleCode, &u.Enabled, &createdAt); err != nil {
			return nil, err
		}
		if createdAt != nil {
			u.CreatedAt = stringPtr(*createdAt)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

func (r *serverPgxUserRepo) Update(ctx context.Context, id int64, name, email string, enabled *bool, roleID int64) error {
	var nb any
	if enabled != nil {
		nb = *enabled
	} else {
		nb = nil
	}
	_, err := r.Pool.Exec(ctx,
		`UPDATE ops_users SET name=COALESCE(NULLIF($1,''), name), email=COALESCE(NULLIF($2,''), email),
		        enabled=COALESCE($3, enabled), role_id=COALESCE(NULLIF($4,0), role_id) WHERE id=$5`,
		name, email, nb, roleID, id)
	return err
}

func (r *serverPgxUserRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.Pool.Exec(ctx, `DELETE FROM ops_users WHERE id=$1`, id)
	return err
}

// UpdatePassword writes a new bcrypt hash (admin reset-password path).
func (r *serverPgxUserRepo) UpdatePassword(ctx context.Context, id int64, passwordHash string) error {
	_, err := r.Pool.Exec(ctx, `UPDATE ops_users SET password_hash=$2 WHERE id=$1`, id, passwordHash)
	return err
}

// TOTPSecret / SetTOTPSecret implement auth.TOTPStore (9.4 self-service 2FA).
// Values are AES-256-GCM ciphertext; nil clears the binding.
func (r *serverPgxUserRepo) TOTPSecret(ctx context.Context, userID int64) ([]byte, error) {
	var secret []byte
	err := r.Pool.QueryRow(ctx, `SELECT totp_secret FROM ops_users WHERE id=$1`, userID).Scan(&secret)
	return secret, err
}

func (r *serverPgxUserRepo) SetTOTPSecret(ctx context.Context, userID int64, secret []byte) error {
	_, err := r.Pool.Exec(ctx, `UPDATE ops_users SET totp_secret=$1 WHERE id=$2`, secret, userID)
	return err
}

func stringPtr(t time.Time) *string { s := t.Format(time.RFC3339); return &s }

// ─── offline alert loop ────────────────────────────────────

// startOfflineAlertLoop evaluates the node_offline rule every minute from
// last_heartbeat_at (phase 4.3: the 24h rule now has real input data —
// previously the ingestion path passed 0 hours, so it could never fire).
func startOfflineAlertLoop(ctx context.Context, repo nodeStatusStore, svc *notify.Service) {
	runOfflineAlertLoop(ctx, time.Minute, repo, svc)
}

// runOfflineAlertLoop is the cancellable form used by tests and by graceful
// shutdown: it stops as soon as ctx is done.
func runOfflineAlertLoop(ctx context.Context, interval time.Duration, repo nodeStatusStore, svc *notify.Service) {
	if interval <= 0 {
		interval = time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			evalCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			evaluateOfflineRules(evalCtx, repo, svc)
			cancel()
		}
	}
}

// nodeStatusStore is the slice of the node repo the offline scan needs.
type nodeStatusStore interface {
	List(ctx context.Context, env, keyword string) ([]*node.Node, error)
	MarkOfflineStale(ctx context.Context, before time.Time) (int64, error)
}

// evaluateOfflineRules is split out so tests can drive it directly. It first
// flips nodes whose heartbeat is older than OfflineAfter (90s) to offline,
// so the alert evaluation sees accurate status (H1).
func evaluateOfflineRules(ctx context.Context, repo nodeStatusStore, svc *notify.Service) {
	if repo == nil {
		return
	}
	// H1: flip silent nodes first so the alert evaluation sees real status.
	_, _ = repo.MarkOfflineStale(ctx, time.Now().Add(-node.OfflineAfter))
	if svc == nil {
		return
	}
	nodes, err := repo.List(ctx, "", "")
	if err != nil {
		return
	}
	for _, n := range nodes {
		var offlineHours float64
		if n.LastHBAt != nil {
			offlineHours = time.Since(*n.LastHBAt).Hours()
		} else {
			offlineHours = time.Since(n.CreatedAt).Hours()
		}
		for _, rule := range svc.ActiveRules(ctx) {
			if rule.Type != "node_offline" {
				continue
			}
			if n.Status == "online" {
				// 恢复：清空去重、静默与持续命中状态，下次离线可立即告警。
				svc.ClearFired(rule.Type, n.Name)
				svc.ResetRule(rule.Name, n.Name)
				continue
			}
			svc.EvaluateAndFire(ctx, rule, &n.ID, n.Name, notify.RuleInput{OfflineHours: offlineHours})
		}
	}
}
