package role

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/cliffdev/dockops/internal/db"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

// RoleWithPerms is the role view returned by the settings page.
type RoleWithPerms struct {
	ID          int64    `json:"id"`
	Name        string   `json:"name"`
	Code        string   `json:"code"`
	IsBuiltin   bool     `json:"is_builtin"`
	Descr       string   `json:"descr"`
	Color       string   `json:"color"`
	PermKeys    []string `json:"perm_keys"`
	EnvScope    string   `json:"env_scope"`
	MemberCount int      `json:"member_count"`
}

var (
	// ErrRoleNotFound is returned when a role does not exist.
	ErrRoleNotFound = errors.New("role not found")
	// ErrCodeExists is returned when the role code is already taken.
	ErrCodeExists = errors.New("role code already exists")
	// ErrNameExists is returned when the role name is already taken.
	ErrNameExists = errors.New("role name already exists")
	// ErrBuiltinCodeImmutable is returned when updating a builtin role's code.
	ErrBuiltinCodeImmutable = errors.New("builtin role code cannot be modified")
	// ErrDeleteBuiltin is returned when deleting a builtin role.
	ErrDeleteBuiltin = errors.New("builtin role cannot be deleted")
	// ErrInvalidCode is returned when the role code format is invalid.
	ErrInvalidCode = errors.New("role code must be 2-32 chars of letters/digits/_/- (start with a letter)")
	// ErrAdminPermsLocked is returned when changing the system administrator
	// role's permission matrix: admin always holds every registered perm.
	ErrAdminPermsLocked = errors.New("system administrator permissions are immutable")
	// ErrUnknownPerm is returned when a permission key is not in the registry.
	ErrUnknownPerm = errors.New("unknown permission key")
	// ErrInvalidEnvScope is returned when env_scope is not one of all/prod/staging/dev.
	ErrInvalidEnvScope = errors.New("invalid env_scope: must be one of all, prod, staging, dev")
)

// validEnvScopes is the set of allowed env_scope values.
var validEnvScopes = map[string]bool{"all": true, "prod": true, "staging": true, "dev": true}

// codeRe enforces the role code format: letter start, letters/digits/underscore/hyphen.
var codeRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{1,31}$`)

// ValidateCode normalizes (trim + lower) and validates a role code.
func ValidateCode(code string) (string, error) {
	code = strings.ToLower(strings.TrimSpace(code))
	if !codeRe.MatchString(code) {
		return "", ErrInvalidCode
	}
	return code, nil
}

// Service manages roles + the permission matrix (settings page).
type Service struct {
	Pool   *db.Pool
	Matrix *rbac.RolePermMatrix
}

// NewService wires the role service (pgx + live matrix reload).
func NewService(pool *db.Pool, matrix *rbac.RolePermMatrix) *Service {
	return &Service{Pool: pool, Matrix: matrix}
}

// List returns all roles with their effective permission points.
func (s *Service) List(ctx context.Context) ([]RoleWithPerms, error) {
	if s == nil || s.Pool == nil {
		return nil, errors.New("role service unavailable")
	}
	rows, err := s.Pool.Query(ctx, `
		SELECT r.id, r.name, r.code, r.is_builtin, r.descr, r.color, r.env_scope,
		       (SELECT count(*) FROM ops_users u WHERE u.role_id = r.id)
		FROM ops_roles r ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RoleWithPerms
	for rows.Next() {
		var r RoleWithPerms
		var descr, color *string
		if err := rows.Scan(&r.ID, &r.Name, &r.Code, &r.IsBuiltin, &descr, &color, &r.EnvScope, &r.MemberCount); err != nil {
			return nil, err
		}
		if descr != nil {
			r.Descr = *descr
		}
		if color != nil {
			r.Color = *color
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	permRows, err := s.Pool.Query(ctx,
		`SELECT role_id, perm_key FROM ops_role_perm ORDER BY role_id, perm_key`)
	if err != nil {
		return nil, err
	}
	defer permRows.Close()
	var perms []rolePermRow
	for permRows.Next() {
		var row rolePermRow
		if err := permRows.Scan(&row.RoleID, &row.Key); err != nil {
			return nil, err
		}
		perms = append(perms, row)
	}
	if err := permRows.Err(); err != nil {
		return nil, err
	}
	attachPerms(out, perms)
	return out, nil
}

// rolePermRow is one (role, permission) pair from ops_role_perm.
type rolePermRow struct {
	RoleID int64
	Key    string
}

// attachPerms groups permission rows onto their role in a single pass. The
// previous implementation scanned every role for every row
// (O(roles×perms)); rows for deleted roles are ignored.
func attachPerms(roles []RoleWithPerms, rows []rolePermRow) {
	index := make(map[int64]int, len(roles))
	for i := range roles {
		index[roles[i].ID] = i
	}
	for _, r := range rows {
		if i, ok := index[r.RoleID]; ok {
			roles[i].PermKeys = append(roles[i].PermKeys, r.Key)
		}
	}
}

// Get returns one role by id (used by update/delete guards).
func (s *Service) Get(ctx context.Context, id int64) (*RoleWithPerms, error) {
	rows, err := s.List(ctx)
	if err != nil {
		return nil, err
	}
	for i := range rows {
		if rows[i].ID == id {
			return &rows[i], nil
		}
	}
	return nil, ErrRoleNotFound
}

// Create adds a new (custom) role. Builtin roles cannot be created.
func (s *Service) Create(ctx context.Context, name, code, descr, color string) (int64, error) {
	if s == nil || s.Pool == nil {
		return 0, errors.New("role service unavailable")
	}
	name = strings.TrimSpace(name)
	code, err := ValidateCode(code)
	if err != nil {
		return 0, err
	}
	if name == "" {
		return 0, errors.New("role name is required")
	}
	// Uniqueness is enforced by the DB UNIQUE constraint; probe first for
	// a clean business error, then insert and catch the race anyway.
	var dup int
	err = s.Pool.QueryRow(ctx, `SELECT 1 FROM ops_roles WHERE code=$1 OR name=$2`, code, name).Scan(&dup)
	if err == nil {
		// ambiguous which one collided — check explicitly for a clearer message
		var byCode, byName int
		_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM ops_roles WHERE code=$1`, code).Scan(&byCode)
		_ = s.Pool.QueryRow(ctx, `SELECT COUNT(*) FROM ops_roles WHERE name=$1`, name).Scan(&byName)
		switch {
		case byCode > 0 && byName > 0:
			return 0, fmt.Errorf("%w: %s", ErrCodeExists, code)
		case byCode > 0:
			return 0, fmt.Errorf("%w: %s", ErrCodeExists, code)
		default:
			return 0, fmt.Errorf("%w: %s", ErrNameExists, name)
		}
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, fmt.Errorf("check role uniqueness: %w", err)
	}

	var id int64
	err = s.Pool.QueryRow(ctx,
		`INSERT INTO ops_roles (name, code, descr, color, is_builtin) VALUES ($1,$2,$3,$4,false) RETURNING id`,
		name, code, nilIfEmpty(descr), nilIfEmpty(color)).Scan(&id)
	if err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			return 0, fmt.Errorf("%w: %s", ErrCodeExists, code)
		}
		return 0, fmt.Errorf("create role: %w", err)
	}
	return id, nil
}

// Update edits a role's name/descr/color. The code is immutable for all
// roles (builtin roles' code is protected by design; custom roles keep
// their code stable so historical references stay valid).
func (s *Service) Update(ctx context.Context, id int64, name, descr, color string) error {
	if s == nil || s.Pool == nil {
		return errors.New("role service unavailable")
	}
	if _, err := s.Get(ctx, id); err != nil {
		return err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return errors.New("role name is required")
	}

	// name uniqueness probe (code never changes here)
	var dup int
	err := s.Pool.QueryRow(ctx, `SELECT 1 FROM ops_roles WHERE name=$1 AND id<>$2`, name, id).Scan(&dup)
	if err == nil {
		return fmt.Errorf("%w: %s", ErrNameExists, name)
	}

	_, err = s.Pool.Exec(ctx,
		`UPDATE ops_roles SET name=$1, descr=NULLIF($2,''), color=NULLIF($3,'') WHERE id=$4`,
		name, descr, color, id)
	return err
}

// Delete removes a custom role. Builtin roles cannot be deleted.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if s == nil || s.Pool == nil {
		return errors.New("role service unavailable")
	}
	existing, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if existing.IsBuiltin {
		return fmt.Errorf("%w: %s", ErrDeleteBuiltin, existing.Name)
	}
	if _, err := s.Pool.Exec(ctx, `DELETE FROM ops_roles WHERE id=$1`, id); err != nil {
		return err
	}
	return s.reloadMatrix(ctx)
}

// guardAdminRole refuses permission-matrix writes to the system administrator
// role (code=admin)：admin 默认拥有全部注册权限点且不可修改（422/4226）。
func (s *Service) guardAdminRole(ctx context.Context, roleID int64) error {
	ro, err := s.Get(ctx, roleID)
	if err != nil {
		return err
	}
	if ro.Code == "admin" {
		return ErrAdminPermsLocked
	}
	return nil
}

// GetPerms returns the permission keys for one role.
func (s *Service) GetPerms(ctx context.Context, roleID int64) ([]string, error) {
	rows, err := s.Pool.Query(ctx,
		`SELECT perm_key FROM ops_role_perm WHERE role_id=$1 ORDER BY perm_key`, roleID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var k string
		if err := rows.Scan(&k); err != nil {
			return nil, err
		}
		out = append(out, k)
	}
	return out, rows.Err()
}

// SetPerms replaces a role's permission points and reloads the live RBAC
// matrix — settings changes take effect for subsequent requests without
// a restart (phase 4.3: matrix no longer frozen at boot).
func (s *Service) SetPerms(ctx context.Context, roleID int64, keys []string) error {
	if s == nil || s.Pool == nil {
		return errors.New("role service unavailable")
	}
	if err := s.guardAdminRole(ctx, roleID); err != nil {
		return err
	}
	known := make(map[string]bool, len(rbac.Perms))
	for _, p := range rbac.Perms {
		known[p] = true
	}
	for _, k := range keys {
		if !known[k] {
			return fmt.Errorf("%w: %s", ErrUnknownPerm, k)
		}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `DELETE FROM ops_role_perm WHERE role_id=$1`, roleID); err != nil {
		return fmt.Errorf("clear perms: %w", err)
	}
	for _, k := range keys {
		if _, err := tx.Exec(ctx,
			`INSERT INTO ops_role_perm (role_id, perm_key) VALUES ($1,$2) ON CONFLICT DO NOTHING`,
			roleID, k); err != nil {
			return fmt.Errorf("insert perm %s: %w", k, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit perms: %w", err)
	}
	if err := s.reloadMatrix(ctx); err != nil {
		return fmt.Errorf("reload matrix: %w", err)
	}
	return nil
}

// SetPermsAndScope atomically replaces a role's permission points and
// environment scope in a single transaction, then reloads the live RBAC
// matrix (T4.3 / R-IAM-08). On failure the DB and in-memory matrix are
// unchanged.
func (s *Service) SetPermsAndScope(ctx context.Context, roleID int64, keys []string, envScope string) error {
	if s == nil || s.Pool == nil {
		return errors.New("role service unavailable")
	}
	if !validEnvScopes[envScope] {
		return ErrInvalidEnvScope
	}
	if err := s.guardAdminRole(ctx, roleID); err != nil {
		return err
	}
	known := make(map[string]bool, len(rbac.Perms))
	for _, p := range rbac.Perms {
		known[p] = true
	}
	for _, k := range keys {
		if !known[k] {
			return fmt.Errorf("%w: %s", ErrUnknownPerm, k)
		}
	}
	tx, err := s.Pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin tx: %w", err)
	}
	defer tx.Rollback(ctx)
	if _, err := tx.Exec(ctx, `UPDATE ops_roles SET env_scope=$1 WHERE id=$2`, envScope, roleID); err != nil {
		return fmt.Errorf("update env_scope: %w", err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM ops_role_perm WHERE role_id=$1`, roleID); err != nil {
		return fmt.Errorf("clear perms: %w", err)
	}
	for _, k := range keys {
		if _, err := tx.Exec(ctx,
			`INSERT INTO ops_role_perm (role_id, perm_key) VALUES ($1,$2) ON CONFLICT DO NOTHING`,
			roleID, k); err != nil {
			return fmt.Errorf("insert perm %s: %w", k, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit perms+scope: %w", err)
	}
	if err := s.reloadMatrix(ctx); err != nil {
		return fmt.Errorf("reload matrix: %w", err)
	}
	return nil
}

// ReloadMatrix loads the live RBAC matrix from the database. The server calls
// it once at startup: SeedDefaultMatrix only fills name→perms, while JWT/WS
// authorisation resolves roles by stable code and reads env_scope by code.
// Without this call every WS channel (metrics/logs/term/images) is denied.
func (s *Service) ReloadMatrix(ctx context.Context) error {
	return s.reloadMatrix(ctx)
}

// reloadMatrix rebuilds the in-process matrix from ops_role_perm + ops_roles.
// Both name→perms and code→perms maps are populated so that role renames
// do not invalidate existing sessions (T2.4 Part B: JWT carries rcode).
// Env scopes are loaded by code into envsByCode (T4.3).
func (s *Service) reloadMatrix(ctx context.Context) error {
	rows, err := s.Pool.Query(ctx,
		`SELECT r.name, r.code, p.perm_key FROM ops_roles r
		 JOIN ops_role_perm p ON p.role_id = r.id ORDER BY r.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	byRole := map[string][]string{}
	byCode := map[string][]string{}
	for rows.Next() {
		var name, code, key string
		if err := rows.Scan(&name, &code, &key); err != nil {
			return err
		}
		byRole[name] = append(byRole[name], key)
		if code != "" {
			byCode[code] = append(byCode[code], key)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}

	envRows, err := s.Pool.Query(ctx, `SELECT code, env_scope FROM ops_roles WHERE code<>''`)
	if err != nil {
		return err
	}
	defer envRows.Close()
	envsByCode := map[string]string{}
	for envRows.Next() {
		var code, env string
		if err := envRows.Scan(&code, &env); err != nil {
			return err
		}
		if env == "all" {
			env = ""
		}
		envsByCode[code] = env
	}
	if err := envRows.Err(); err != nil {
		return err
	}

	if s.Matrix != nil {
		s.Matrix.ReplaceAll(byRole)
		s.Matrix.ReplaceAllByCode(byCode)
		s.Matrix.ReplaceAllWithEnv(byCode, envsByCode)
	}
	return nil
}

func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}
