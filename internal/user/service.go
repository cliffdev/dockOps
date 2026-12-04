package user

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

// adminRoleName 是系统管理员（超级管理员）的角色名；用户表关联的角色名。
// 授权限制以角色 code 判定时由 handler 层结合 ops_roles.code（admin）校验。
const adminRoleName = "系统管理员"

// User represents a platform user.
type User struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Email     string  `json:"email"`
	RoleID    int64   `json:"role_id"`
	Role      string  `json:"role"`
	RoleCode  string  `json:"role_code"`
	Enabled   bool    `json:"enabled"`
	CreatedAt *string `json:"created_at,omitempty"`
}

var (
	ErrUserNotFound     = errors.New("user not found")
	ErrEmailExists      = errors.New("email already exists")
	ErrPasswordWeak     = errors.New("password must be at least 8 chars with upper and lower case")
	ErrPasswordTooLong  = errors.New("password must not exceed 72 bytes")
	ErrInvalidProfile   = errors.New("invalid email or name")
	ErrCannotDeleteSelf = errors.New("cannot delete your own account")
	// 超级管理员保护：系统管理员账号一律不可删除、不可停用/降级（422/4229）。
	ErrCannotDeleteAdmin = errors.New("system administrator accounts cannot be deleted")
	ErrAdminProtected    = errors.New("system administrator accounts cannot be disabled or demoted")
	// 自助修改密码：当前密码校验失败 / 新旧密码相同。
	ErrOldPasswordMismatch = errors.New("current password is incorrect")
	ErrPasswordUnchanged   = errors.New("new password must differ from the current one")
)

var passwordRe = regexp.MustCompile(`^.{8,}$`)
var hasUpper = regexp.MustCompile(`[A-Z]`)
var hasLower = regexp.MustCompile(`[a-z]`)
var emailRe = regexp.MustCompile(`^[^@\s]+@[^@\s]+\.[^@\s]+$`)

// maxPasswordBytes 是 bcrypt 的输入上限：超过会静默截断，必须提前拒绝。
const maxPasswordBytes = 72

// ValidatePassword checks the password policy: ≥8 chars with upper and lower,
// and at most 72 bytes (bcrypt truncation boundary, L10).
func ValidatePassword(pw string) error {
	if len(pw) > maxPasswordBytes {
		return ErrPasswordTooLong
	}
	if !passwordRe.MatchString(pw) || !hasUpper.MatchString(pw) || !hasLower.MatchString(pw) {
		return ErrPasswordWeak
	}
	return nil
}

// maxEmailLen 是 RFC 5321 的地址长度上限。
const maxEmailLen = 254

// maxNameRunes 限制显示名长度，避免异常长的值破坏列表布局。
const maxNameRunes = 64

// ValidateUserProfile 校验邮箱格式与显示名（L10）。
func ValidateUserProfile(email, name string) error {
	if !validEmail(email) || !validName(name) {
		return ErrInvalidProfile
	}
	return nil
}

func validEmail(email string) bool {
	email = strings.TrimSpace(email)
	return email != "" && len(email) <= maxEmailLen && emailRe.MatchString(email)
}

func validName(name string) bool {
	name = strings.TrimSpace(name)
	return name != "" && len([]rune(name)) <= maxNameRunes
}

// UserRepo abstracts user DB operations.
type UserRepo interface {
	Create(ctx context.Context, name, email, passwordHash string, roleID int64) (int64, error)
	GetByEmail(ctx context.Context, email string) (*User, []byte, error)
	GetByID(ctx context.Context, id int64) (*User, []byte, error)
	List(ctx context.Context) ([]*User, error)
	Update(ctx context.Context, id int64, name, email string, enabled *bool, roleID int64) error
	UpdatePassword(ctx context.Context, id int64, passwordHash string) error
	Delete(ctx context.Context, id int64) error
}

// Service handles user CRUD.
type Service struct {
	repo UserRepo
}

// NewService creates a user service.
func NewService(repo UserRepo) *Service {
	return &Service{repo: repo}
}

// Create validates password and creates user.
func (s *Service) Create(ctx context.Context, name, email, password string, roleID int64) (int64, error) {
	if err := ValidateUserProfile(email, name); err != nil {
		return 0, err
	}
	if err := ValidatePassword(password); err != nil {
		return 0, err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return 0, fmt.Errorf("hash password: %w", err)
	}
	id, err := s.repo.Create(ctx, name, email, string(hash), roleID)
	if err != nil {
		return 0, err
	}
	return id, nil
}

// List returns all users.
func (s *Service) List(ctx context.Context) ([]*User, error) {
	return s.repo.List(ctx)
}

// ToggleEnabled enables or disables a user.
// 系统管理员账号不可停用（超级管理员保护）。
func (s *Service) ToggleEnabled(ctx context.Context, id int64, enabled bool) error {
	if !enabled {
		if err := s.guardAdminTarget(ctx, id, true, 0); err != nil {
			return err
		}
	}
	return s.repo.Update(ctx, id, "", "", &enabled, 0)
}

// guardAdminTarget 在目标用户是系统管理员且本次变更会停用或降级它时返回
// ErrAdminProtected。查询失败（用户不存在等）不拦截，保持 repo 层原有语义。
// roleID==0 表示不修改角色。
func (s *Service) guardAdminTarget(ctx context.Context, id int64, disabling bool, roleID int64) error {
	u, _, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return nil
	}
	if u.Role != adminRoleName {
		return nil
	}
	if disabling || (roleID != 0 && roleID != u.RoleID) {
		return ErrAdminProtected
	}
	return nil
}

// Update edits a user's name/email/enabled/role. A nil enabled keeps the
// current value (COALESCE); a non-nil pointer explicitly sets the state.
// 系统管理员账号不可停用/降级（授予 admin 角色的身份校验在 handler 层）。
func (s *Service) Update(ctx context.Context, id int64, name, email string, enabled *bool, roleID int64) error {
	// 部分更新：只校验实际提交的字段（空串表示不修改）。
	if email != "" && !validEmail(email) {
		return ErrInvalidProfile
	}
	if name != "" && !validName(name) {
		return ErrInvalidProfile
	}
	if err := s.guardAdminTarget(ctx, id, enabled != nil && !*enabled, roleID); err != nil {
		return err
	}
	return s.repo.Update(ctx, id, name, email, enabled, roleID)
}

// Delete removes a user with protection: cannot delete self, and system
// administrator accounts are never deletable (超级管理员保护，422/4229)。
func (s *Service) Delete(ctx context.Context, id, actorID int64) error {
	if id == actorID {
		return ErrCannotDeleteSelf
	}
	u, _, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if u.Role == adminRoleName {
		return ErrCannotDeleteAdmin
	}
	return s.repo.Delete(ctx, id)
}

// ResetPassword resets a user's password. An empty password generates a
// random one (policy-compliant). The effective password is returned once so
// the admin can hand it over; only the bcrypt hash is stored.
func (s *Service) ResetPassword(ctx context.Context, id int64, password string) (string, error) {
	if _, _, err := s.repo.GetByID(ctx, id); err != nil {
		return "", err
	}
	if password == "" {
		password = GenerateRandomPassword()
	}
	if err := ValidatePassword(password); err != nil {
		return "", err
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hash password: %w", err)
	}
	if err := s.repo.UpdatePassword(ctx, id, string(hash)); err != nil {
		return "", err
	}
	return password, nil
}

// ChangePassword lets a user rotate their own password. The current password
// must match the stored bcrypt hash (self-service proof of possession); the
// new password must satisfy the same policy as creation and differ from the
// old one. Only the hash is persisted.
func (s *Service) ChangePassword(ctx context.Context, id int64, oldPassword, newPassword string) error {
	_, hash, err := s.repo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if err := bcrypt.CompareHashAndPassword(hash, []byte(oldPassword)); err != nil {
		return ErrOldPasswordMismatch
	}
	if oldPassword == newPassword {
		return ErrPasswordUnchanged
	}
	if err := ValidatePassword(newPassword); err != nil {
		return err
	}
	h, err := bcrypt.GenerateFromPassword([]byte(newPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	return s.repo.UpdatePassword(ctx, id, string(h))
}

// GenerateRandomPassword returns a 12-char password (lower+upper+digit from
// a readable alphabet, crypto/rand) that always passes ValidatePassword.
func GenerateRandomPassword() string {
	const lower = "abcdefghjkmnpqrstuvwxyz"
	const upper = "ABCDEFGHJKLMNPQRSTUVWXYZ"
	const digits = "23456789"
	all := lower + upper + digits
	pick := func(set string) byte {
		n, err := rand.Int(rand.Reader, big.NewInt(int64(len(set))))
		if err != nil {
			panic(err) // crypto/rand failure is unrecoverable
		}
		return set[n.Int64()]
	}
	b := make([]byte, 0, 12)
	b = append(b, pick(lower), pick(upper), pick(digits))
	for len(b) < 12 {
		b = append(b, pick(all))
	}
	// Fisher-Yates shuffle so the guaranteed prefixes are not predictable.
	for i := len(b) - 1; i > 0; i-- {
		j, _ := rand.Int(rand.Reader, big.NewInt(int64(i+1)))
		b[i], b[j.Int64()] = b[j.Int64()], b[i]
	}
	return string(b)
}

func IsDuplicate(err error) bool {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code == "23505"
	}
	return false
}

func isDuplicate(err error) bool { return IsDuplicate(err) }
