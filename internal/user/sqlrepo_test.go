package user

// SQLUserRepo 是测试专用的 UserRepo 实现：生产装配使用 server 包内的 pgx
// 实现（internal/server/admin.go）。保留在 _test.go 中既避免把第二套 SQL
// 仓储编进生产二进制，也让 user.Service 的数据库级行为继续有覆盖（L3）。

import (
	"context"
	"database/sql"
)

var _ UserRepo = (*SQLUserRepo)(nil)

// SQLUserRepo is a PostgreSQL-backed UserRepo.
type SQLUserRepo struct {
	DB *sql.DB
}

func (r *SQLUserRepo) Create(ctx context.Context, name, email, passwordHash string, roleID int64) (int64, error) {
	var id int64
	err := r.DB.QueryRowContext(ctx,
		`INSERT INTO ops_users (name, email, password_hash, role_id)
		 VALUES ($1,$2,$3, COALESCE(NULLIF($4,0),(SELECT id FROM ops_roles WHERE name='只读访客'))) RETURNING id`,
		name, email, passwordHash, roleID).Scan(&id)
	if isDuplicate(err) {
		return 0, ErrEmailExists
	}
	return id, err
}

func (r *SQLUserRepo) GetByEmail(ctx context.Context, email string) (*User, []byte, error) {
	u := &User{}
	var totpSecret []byte
	var pwHash string
	var roleID sql.NullInt64
	err := r.DB.QueryRowContext(ctx,
		`SELECT u.id, u.name, u.email, u.password_hash, u.totp_secret, u.enabled, u.role_id,
		        COALESCE(r.name,'只读访客'), COALESCE(r.code,''), u.created_at
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id WHERE u.email=$1`,
		email).Scan(&u.ID, &u.Name, &u.Email, &pwHash, &totpSecret, &u.Enabled, &roleID, &u.Role, &u.RoleCode, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil, ErrUserNotFound
	}
	if roleID.Valid {
		u.RoleID = roleID.Int64
	}
	// 第二返回值是 bcrypt 密码哈希（与 mock 实现一致，GetByID/GetByEmail 同语义）。
	return u, []byte(pwHash), err
}

func (r *SQLUserRepo) GetByID(ctx context.Context, id int64) (*User, []byte, error) {
	u := &User{}
	var totpSecret []byte
	var pwHash string
	var roleID sql.NullInt64
	err := r.DB.QueryRowContext(ctx,
		`SELECT u.id, u.name, u.email, u.password_hash, u.totp_secret, u.enabled, u.role_id,
		        COALESCE(r.name,'只读访客'), COALESCE(r.code,''), u.created_at
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id WHERE u.id=$1`,
		id).Scan(&u.ID, &u.Name, &u.Email, &pwHash, &totpSecret, &u.Enabled, &roleID, &u.Role, &u.RoleCode, &u.CreatedAt)
	if err == sql.ErrNoRows {
		return nil, nil, ErrUserNotFound
	}
	if roleID.Valid {
		u.RoleID = roleID.Int64
	}
	return u, []byte(pwHash), err
}

func (r *SQLUserRepo) List(ctx context.Context) ([]*User, error) {
	rows, err := r.DB.QueryContext(ctx,
		`SELECT u.id, u.name, u.email, u.role_id, COALESCE(r.name,''), COALESCE(r.code,''), u.enabled, u.created_at
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id ORDER BY u.created_at DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*User
	for rows.Next() {
		u := &User{}
		var roleID sql.NullInt64
		if err := rows.Scan(&u.ID, &u.Name, &u.Email, &roleID, &u.Role, &u.RoleCode, &u.Enabled, &u.CreatedAt); err != nil {
			return nil, err
		}
		if roleID.Valid {
			u.RoleID = roleID.Int64
		}
		out = append(out, u)
	}
	return out, nil
}

func (r *SQLUserRepo) Update(ctx context.Context, id int64, name, email string, enabled *bool, roleID int64) error {
	var nb sql.NullBool
	if enabled != nil {
		nb = sql.NullBool{Bool: *enabled, Valid: true}
	}
	_, err := r.DB.ExecContext(ctx,
		`UPDATE ops_users SET name=COALESCE(NULLIF($1,''), name), email=COALESCE(NULLIF($2,''), email),
		        enabled=COALESCE($3, enabled), role_id=COALESCE(NULLIF($4,0), role_id) WHERE id=$5`,
		name, email, nb, roleID, id)
	return err
}

func (r *SQLUserRepo) UpdatePassword(ctx context.Context, id int64, passwordHash string) error {
	_, err := r.DB.ExecContext(ctx, `UPDATE ops_users SET password_hash=$2 WHERE id=$1`, id, passwordHash)
	return err
}

func (r *SQLUserRepo) Delete(ctx context.Context, id int64) error {
	_, err := r.DB.ExecContext(ctx, `DELETE FROM ops_users WHERE id=$1`, id)
	return err
}
