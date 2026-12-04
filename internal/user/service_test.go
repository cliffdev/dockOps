package user

import (
	"context"
	"errors"
	"regexp"
	"testing"

	"golang.org/x/crypto/bcrypt"
)

func TestValidatePassword(t *testing.T) {
	tests := []struct {
		pw   string
		want bool
	}{
		{"Short1", false},        // <8
		{"alllowercase1", false}, // no upper
		{"ALLUPPERCASE1", false}, // no lower
		{"NoDigitsHere", true},   // passes: ≥8 chars, has upper+lower (digits not required)
		{"ValidPass1", true},
		{"Abcdefg1", true},
		{"Admin@123", true},
	}
	for _, tt := range tests {
		err := ValidatePassword(tt.pw)
		got := err == nil
		if got != tt.want {
			t.Errorf("ValidatePassword(%q) = %v, want %v (err=%v)", tt.pw, got, tt.want, err)
		}
	}
}

type mockUserRepo struct {
	users  map[string]*User
	pwHash map[int64]string
}

func newMockUserRepo() *mockUserRepo {
	return &mockUserRepo{users: make(map[string]*User), pwHash: make(map[int64]string)}
}

func (r *mockUserRepo) Create(ctx context.Context, name, email, passwordHash string, roleID int64) (int64, error) {
	if _, ok := r.users[email]; ok {
		return 0, ErrEmailExists
	}
	id := int64(len(r.users) + 1)
	r.users[email] = &User{ID: id, Name: name, Email: email, RoleID: roleID, Enabled: true}
	r.pwHash[id] = passwordHash
	return id, nil
}

func (r *mockUserRepo) GetByEmail(ctx context.Context, email string) (*User, []byte, error) {
	u, ok := r.users[email]
	if !ok {
		return nil, nil, ErrUserNotFound
	}
	return u, nil, nil
}

func (r *mockUserRepo) GetByID(ctx context.Context, id int64) (*User, []byte, error) {
	for _, u := range r.users {
		if u.ID == id {
			return u, []byte(r.pwHash[id]), nil
		}
	}
	return nil, nil, ErrUserNotFound
}

func (r *mockUserRepo) List(ctx context.Context) ([]*User, error) {
	var out []*User
	for _, u := range r.users {
		out = append(out, u)
	}
	return out, nil
}

func (r *mockUserRepo) Update(ctx context.Context, id int64, name, email string, enabled *bool, roleID int64) error {
	for _, u := range r.users {
		if u.ID == id {
			if enabled != nil {
				u.Enabled = *enabled
			}
			if roleID != 0 {
				u.RoleID = roleID
			}
			if name != "" {
				u.Name = name
			}
			if email != "" {
				u.Email = email
			}
			return nil
		}
	}
	return ErrUserNotFound
}

func (r *mockUserRepo) UpdatePassword(ctx context.Context, id int64, passwordHash string) error {
	for _, u := range r.users {
		if u.ID == id {
			r.pwHash[id] = passwordHash
			return nil
		}
	}
	return ErrUserNotFound
}

func (r *mockUserRepo) Delete(ctx context.Context, id int64) error {
	for email, u := range r.users {
		if u.ID == id {
			delete(r.users, email)
			return nil
		}
	}
	return ErrUserNotFound
}

func TestUserCreate(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)

	id, err := svc.Create(context.Background(), "testuser", "test@x.local", "ValidPass1", 0)
	if err != nil {
		t.Fatalf("Create() error: %v", err)
	}
	if id == 0 {
		t.Error("id should not be 0")
	}
}

func TestUserCreateWeakPassword(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)

	_, err := svc.Create(context.Background(), "testuser", "test@x.local", "short", 0)
	if err != ErrPasswordWeak {
		t.Errorf("err = %v, want ErrPasswordWeak", err)
	}
}

func TestUserCreateDuplicateEmail(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)
	svc.Create(context.Background(), "u1", "dup@x.local", "ValidPass1", 0)

	_, err := svc.Create(context.Background(), "u2", "dup@x.local", "ValidPass2", 0)
	if err != ErrEmailExists {
		t.Errorf("err = %v, want ErrEmailExists", err)
	}
}

func TestUserToggleEnabled(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)
	id, _ := svc.Create(context.Background(), "u", "u@x.local", "ValidPass1", 0)

	if err := svc.ToggleEnabled(context.Background(), id, false); err != nil {
		t.Fatalf("ToggleEnabled() error: %v", err)
	}

	users, _ := svc.List(context.Background())
	for _, u := range users {
		if u.ID == id && u.Enabled {
			t.Error("user should be disabled")
		}
	}
}

func TestUserDelete(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)
	id, _ := svc.Create(context.Background(), "u", "u@x.local", "ValidPass1", 0)

	if err := svc.Delete(context.Background(), id, 999); err != nil {
		t.Fatalf("Delete() error: %v", err)
	}

	users, _ := svc.List(context.Background())
	if len(users) != 0 {
		t.Error("user should be deleted")
	}
}

// H16: role assignment flows through the user service.
func TestCreateAndUpdateUserRole(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)

	id, err := svc.Create(context.Background(), "Ops", "ops@example.com", "ValidPass1", 3)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	u, _, _ := repo.GetByID(context.Background(), id)
	if u.RoleID != 3 {
		t.Errorf("created role_id = %d, want 3", u.RoleID)
	}

	if err := svc.Update(context.Background(), id, "", "", boolPtr(true), 4); err != nil {
		t.Fatalf("Update: %v", err)
	}
	u, _, _ = repo.GetByID(context.Background(), id)
	if u.RoleID != 4 {
		t.Errorf("updated role_id = %d, want 4", u.RoleID)
	}

	// roleID 0 keeps the current role (toggle enabled path).
	if err := svc.ToggleEnabled(context.Background(), id, false); err != nil {
		t.Fatalf("ToggleEnabled: %v", err)
	}
	u, _, _ = repo.GetByID(context.Background(), id)
	if u.RoleID != 4 {
		t.Errorf("role changed on toggle: %d, want 4", u.RoleID)
	}
}
// 超级管理员保护（422/4229）：系统管理员账号不可删除、不可停用/降级。
func TestDeleteAdminAccountRefused(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)
	_, err := svc.Create(context.Background(), "root", "root@x.local", "ValidPass1", 1)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	repo.users["root@x.local"].Role = adminRoleName

	if err := svc.Delete(context.Background(), 1, 999); err != ErrCannotDeleteAdmin {
		t.Errorf("Delete(admin) = %v, want ErrCannotDeleteAdmin", err)
	}
	if err := svc.Update(context.Background(), 1, "", "", boolPtr(false), 0); err != ErrAdminProtected {
		t.Errorf("disable admin = %v, want ErrAdminProtected", err)
	}
	if err := svc.Update(context.Background(), 1, "", "", nil, 2); err != ErrAdminProtected {
		t.Errorf("demote admin = %v, want ErrAdminProtected", err)
	}
	if err := svc.ToggleEnabled(context.Background(), 1, false); err != ErrAdminProtected {
		t.Errorf("ToggleEnabled(admin,false) = %v, want ErrAdminProtected", err)
	}
	// 同角色 role_id 不算降级，改名/改邮箱不受限。
	if err := svc.Update(context.Background(), 1, "root2", "", nil, 0); err != nil {
		t.Errorf("rename admin = %v, want nil", err)
	}
	if err := svc.ToggleEnabled(context.Background(), 1, true); err != nil {
		t.Errorf("enable admin = %v, want nil", err)
	}
}

// 重置密码：显式密码与随机生成两条路径，旧 hash 必须失效。
func TestResetPassword(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)
	id, _ := svc.Create(context.Background(), "u", "u@x.local", "OldPass1", 0)

	pw, err := svc.ResetPassword(context.Background(), id, "NewPass1x")
	if err != nil || pw != "NewPass1x" {
		t.Fatalf("ResetPassword(manual) = %q, %v", pw, err)
	}
	_, hash, _ := repo.GetByID(context.Background(), id)
	if bcrypt.CompareHashAndPassword(hash, []byte("NewPass1x")) != nil {
		t.Error("stored hash must match the new password")
	}

	pw, err = svc.ResetPassword(context.Background(), id, "")
	if err != nil {
		t.Fatalf("ResetPassword(random) error: %v", err)
	}
	if len(pw) != 12 {
		t.Errorf("random password length = %d, want 12", len(pw))
	}
	if !regexp.MustCompile(`[a-z]`).MatchString(pw) || !regexp.MustCompile(`[A-Z]`).MatchString(pw) || !regexp.MustCompile(`[0-9]`).MatchString(pw) {
		t.Errorf("random password %q fails policy", pw)
	}
	_, hash, _ = repo.GetByID(context.Background(), id)
	if bcrypt.CompareHashAndPassword(hash, []byte(pw)) != nil {
		t.Error("stored hash must match the random password")
	}
	if _, err := svc.ResetPassword(context.Background(), 999, ""); err != ErrUserNotFound {
		t.Errorf("ResetPassword(missing) = %v, want ErrUserNotFound", err)
	}
	if _, err := svc.ResetPassword(context.Background(), id, "short"); err != ErrPasswordWeak {
		t.Errorf("ResetPassword(weak) = %v, want ErrPasswordWeak", err)
	}
}

func boolPtr(b bool) *bool { return &b }

// 自助修改密码：必须校验当前密码、新密码策略，并让旧密码立即失效。
func TestChangePassword(t *testing.T) {
	repo := newMockUserRepo()
	svc := NewService(repo)
	id, err := svc.Create(context.Background(), "u", "u@x.local", "OldPass1", 0)
	if err != nil {
		t.Fatal(err)
	}

	if err := svc.ChangePassword(context.Background(), id, "WrongPass1", "NewPass1x"); !errors.Is(err, ErrOldPasswordMismatch) {
		t.Errorf("wrong old password = %v, want ErrOldPasswordMismatch", err)
	}
	if err := svc.ChangePassword(context.Background(), id, "OldPass1", "weak"); !errors.Is(err, ErrPasswordWeak) {
		t.Errorf("weak new password = %v, want ErrPasswordWeak", err)
	}
	if err := svc.ChangePassword(context.Background(), id, "OldPass1", "OldPass1"); !errors.Is(err, ErrPasswordUnchanged) {
		t.Errorf("same password = %v, want ErrPasswordUnchanged", err)
	}
	if err := svc.ChangePassword(context.Background(), 999, "OldPass1", "NewPass1x"); !errors.Is(err, ErrUserNotFound) {
		t.Errorf("missing user = %v, want ErrUserNotFound", err)
	}

	if err := svc.ChangePassword(context.Background(), id, "OldPass1", "NewPass1x"); err != nil {
		t.Fatalf("ChangePassword() error: %v", err)
	}
	_, hash, _ := repo.GetByID(context.Background(), id)
	if bcrypt.CompareHashAndPassword(hash, []byte("NewPass1x")) != nil {
		t.Error("stored hash must match the new password")
	}
	if bcrypt.CompareHashAndPassword(hash, []byte("OldPass1")) == nil {
		t.Error("old password must stop working after a change")
	}
}
