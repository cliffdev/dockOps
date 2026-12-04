package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/user"
	"golang.org/x/crypto/bcrypt"
)

// fakeUserRepoAPI 是 change-password handler 所需的最小用户仓储。
type fakeUserRepoAPI struct {
	users  map[int64]*user.User
	hashes map[int64]string
	nextID int64
}

func newFakeUserRepoAPI() *fakeUserRepoAPI {
	return &fakeUserRepoAPI{users: map[int64]*user.User{}, hashes: map[int64]string{}}
}

func (r *fakeUserRepoAPI) Create(ctx context.Context, name, email, hash string, roleID int64) (int64, error) {
	r.nextID++
	r.users[r.nextID] = &user.User{ID: r.nextID, Name: name, Email: email, Enabled: true}
	r.hashes[r.nextID] = hash
	return r.nextID, nil
}
func (r *fakeUserRepoAPI) GetByEmail(ctx context.Context, email string) (*user.User, []byte, error) {
	for _, u := range r.users {
		if u.Email == email {
			return u, []byte(r.hashes[u.ID]), nil
		}
	}
	return nil, nil, user.ErrUserNotFound
}
func (r *fakeUserRepoAPI) GetByID(ctx context.Context, id int64) (*user.User, []byte, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, nil, user.ErrUserNotFound
	}
	return u, []byte(r.hashes[id]), nil
}
func (r *fakeUserRepoAPI) List(ctx context.Context) ([]*user.User, error) {
	out := make([]*user.User, 0, len(r.users))
	for _, u := range r.users {
		out = append(out, u)
	}
	return out, nil
}
func (r *fakeUserRepoAPI) Update(ctx context.Context, id int64, name, email string, enabled *bool, roleID int64) error {
	return nil
}
func (r *fakeUserRepoAPI) UpdatePassword(ctx context.Context, id int64, hash string) error {
	r.hashes[id] = hash
	return nil
}
func (r *fakeUserRepoAPI) Delete(ctx context.Context, id int64) error { return nil }

func doChangePassword(t *testing.T, h http.HandlerFunc, userID int64, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest("POST", "/api/v1/auth/password", strings.NewReader(body))
	req = req.WithContext(context.WithValue(req.Context(), auth.UserContextKey, &auth.Claims{UserID: userID}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// 自助修改密码只要求登录态，不挂 settings:admin：普通用户也能改自己的密码。
func TestChangePasswordHandler(t *testing.T) {
	if perm, _, _, ok := routePerm("POST", "/api/v1/auth/password"); !ok || perm != "" {
		t.Fatalf("routePerm(auth/password) = %q, %v; want authenticated-only (no perm)", perm, ok)
	}

	repo := newFakeUserRepoAPI()
	svc := user.NewService(repo)
	id, err := svc.Create(context.Background(), "alice", "alice@x.local", "OldPass1", 0)
	if err != nil {
		t.Fatal(err)
	}
	h := changePasswordHandler(svc)

	// 当前密码错误：422/4227，不能是 401（前端 401 会触发登出/刷新流程）。
	rec := doChangePassword(t, h, id, `{"old_password":"WrongPass1","new_password":"NewPass1x"}`)
	if rec.Code != 422 {
		t.Fatalf("wrong old password status = %d, body %s", rec.Code, rec.Body.String())
	}
	var resp map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if code, _ := resp["code"].(float64); int(code) != 4227 {
		t.Errorf("error code = %v, want 4227", resp["code"])
	}

	// 新密码不符合策略：422/4227。
	rec = doChangePassword(t, h, id, `{"old_password":"OldPass1","new_password":"weak"}`)
	if rec.Code != 422 {
		t.Fatalf("weak new password status = %d, body %s", rec.Code, rec.Body.String())
	}

	// 正常修改。
	rec = doChangePassword(t, h, id, `{"old_password":"OldPass1","new_password":"NewPass1x"}`)
	if rec.Code != 200 {
		t.Fatalf("change password status = %d, body %s", rec.Code, rec.Body.String())
	}
	if bcrypt.CompareHashAndPassword([]byte(repo.hashes[id]), []byte("NewPass1x")) != nil {
		t.Error("stored hash must match the new password")
	}

	// 缺少字段：400。
	rec = doChangePassword(t, h, id, `{"old_password":"NewPass1x"}`)
	if rec.Code != 400 {
		t.Fatalf("missing new password status = %d, body %s", rec.Code, rec.Body.String())
	}
}
