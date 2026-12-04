package api

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/cliffdev/dockops/internal/registry"
	"github.com/cliffdev/dockops/internal/role"
	"github.com/cliffdev/dockops/internal/user"
	"github.com/go-chi/chi/v5"
)

// allowGrantAdmin 仅当操作者自身是系统管理员（角色 code=admin）时允许授予
// 系统管理员角色（创建用户或改角色）。其他持有 settings:admin 的自定义角色
// 不得制造新的超级管理员。角色查询失败不拦截：同一 DB 上后续写入受外键
// 约束，不存在“查询失败但写入成功”的路径。
func allowGrantAdmin(r *http.Request, roles *role.Service, roleID int64) bool {
	if roles == nil {
		return true
	}
	ro, err := roles.Get(r.Context(), roleID)
	if err != nil || ro.Code != "admin" {
		return true
	}
	claims, ok := r.Context().Value(auth.UserContextKey).(*auth.Claims)
	if !ok || claims == nil {
		return false
	}
	return claims.RoleCode == "admin" || claims.Role == "系统管理员"
}

// permissionsHandler returns the permission registry grouped by module with
// Chinese labels (settings 权限矩阵渲染源，单一来源在 rbac.PermGroups)。
func permissionsHandler() http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, 200, rbac.PermGroups)
	}
}

// ─── users (P1 §3.9) ─────────────────────────────────────────

func userListHandler(svc *user.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		users, err := svc.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, users)
	}
}

func userCreateHandler(svc *user.Service, roles *role.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Name     string `json:"name"`
			Email    string `json:"email"`
			Password string `json:"password"`
			RoleID   int64  `json:"role_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		if body.RoleID != 0 && !allowGrantAdmin(r, roles, body.RoleID) {
			writeErr(w, 403, 4003, "仅系统管理员可授予系统管理员角色")
			return
		}
		id, err := svc.Create(r.Context(), body.Name, body.Email, body.Password, body.RoleID)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"id": id, "name": body.Name, "email": body.Email})
	}
}

func userUpdateHandler(svc *user.Service, sessions *auth.SessionStore, roles *role.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid user id")
			return
		}
		var body struct {
			Name    string `json:"name"`
			Email   string `json:"email"`
			Enabled *bool  `json:"enabled"`
			RoleID  int64  `json:"role_id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		if body.RoleID != 0 && !allowGrantAdmin(r, roles, body.RoleID) {
			writeErr(w, 403, 4003, "仅系统管理员可授予系统管理员角色")
			return
		}
		if err := svc.Update(r.Context(), id, body.Name, body.Email, body.Enabled, body.RoleID); err != nil {
			writeDomainErr(w, err)
			return
		}
		if sessions != nil {
			disabled := body.Enabled != nil && !*body.Enabled
			roleChanged := body.RoleID != 0
			if disabled || roleChanged {
				sessions.RevokeRefreshByUser(id)
			}
		}
		writeJSON(w, 200, map[string]string{"status": "updated"})
	}
}

func userDeleteHandler(svc *user.Service, sessions *auth.SessionStore, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid user id")
			return
		}
		actorID := userIDFrom(r)
		if err := svc.Delete(r.Context(), id, actorID); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		if sessions != nil {
			sessions.RevokeRefreshByUser(id)
		}
		w.WriteHeader(204)
	}
}

// userResetPasswordHandler resets a user's password (admin action, sensitive:
// confirmation token required). An omitted/empty password generates a random
// one; the effective password is returned once in the response. The request
// password field is masked by the audit middleware (audit/mask.go).
func userResetPasswordHandler(svc *user.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid user id")
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		if r.Body != nil {
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil && !errors.Is(err, io.EOF) {
				writeErr(w, 400, 4000, "invalid request body")
				return
			}
		}
		pw, err := svc.ResetPassword(r.Context(), id, body.Password)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"password": pw})
	}
}

// changePasswordHandler lets the authenticated user rotate their own
// password. It is scoped to the JWT's user id — no request field can target
// another account, so no permission point is needed (same pattern as the
// self-service 2FA endpoints). The audit middleware masks both password
// fields via their "_password" suffix.
func changePasswordHandler(svc *user.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, ok := r.Context().Value(auth.UserContextKey).(*auth.Claims)
		if !ok || claims == nil {
			writeErr(w, 401, 4001, "authentication required")
			return
		}
		var body struct {
			OldPassword string `json:"old_password"`
			NewPassword string `json:"new_password"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if body.OldPassword == "" || body.NewPassword == "" {
			writeErr(w, 400, 4000, "当前密码与新密码均为必填")
			return
		}
		if err := svc.ChangePassword(r.Context(), claims.UserID, body.OldPassword, body.NewPassword); err != nil {
			// 当前密码错误/新旧相同是输入问题，返回 422 而不是 401：
			// 前端 401 会走刷新令牌/登出流程，会把改密失败误当成会话失效。
			switch {
			case errors.Is(err, user.ErrOldPasswordMismatch):
				writeErr(w, 422, 4227, "当前密码不正确")
			case errors.Is(err, user.ErrPasswordUnchanged):
				writeErr(w, 422, 4227, "新密码不能与当前密码相同")
			default:
				writeDomainErr(w, err)
			}
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	}
}

// ─── roles (P1 §3.9) ─────────────────────────────────────────

func roleListHandler(svc *role.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		roles, err := svc.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, roles)
	}
}

// roleRequest is the create/edit payload. Code is required on create and
// immutable afterwards — builtin roles' codes are locked by the service.
type roleRequest struct {
	Name  string `json:"name"`
	Code  string `json:"code"`
	Descr string `json:"descr"`
	Color string `json:"color"`
}

func roleCreateHandler(svc *role.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body roleRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		id, err := svc.Create(r.Context(), body.Name, body.Code, body.Descr, body.Color)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 201, map[string]any{"id": id, "name": body.Name, "code": body.Code})
	}
}

func roleUpdateHandler(svc *role.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid role id")
			return
		}
		var body roleRequest
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		// code in the payload is intentionally ignored: it is immutable
		// (builtin roles locked forever, custom roles keep stable identity).
		if err := svc.Update(r.Context(), id, body.Name, body.Descr, body.Color); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "updated"})
	}
}

// roleDeleteHandler removes a custom role; builtin roles are refused.
func roleDeleteHandler(svc *role.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid role id")
			return
		}
		if err := svc.Delete(r.Context(), id); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		w.WriteHeader(204)
	}
}

func roleGetPermsHandler(svc *role.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid role id")
			return
		}
		keys, err := svc.GetPerms(r.Context(), id)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"role_id": id, "perm_keys": keys})
	}
}

// roleSetPermsHandler saves a role's matrix — requires a confirmation
// token (sensitive permission change, design 9.6).
func roleSetPermsHandler(svc *role.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid role id")
			return
		}
		if !requireConfirm(w, r, confirm) {
			return
		}
		var body struct {
			PermKeys []string `json:"perm_keys"`
			EnvScope string   `json:"env_scope"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		if body.EnvScope == "" {
			body.EnvScope = "all"
		}
		if err := svc.SetPermsAndScope(r.Context(), id, body.PermKeys, body.EnvScope); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "saved"})
	}
}

// ─── registries (P1 §3.9) ────────────────────────────────────

func registryListHandler(svc *registry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		regs, err := svc.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, regs)
	}
}

func registryCreateHandler(svc *registry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			URL     string `json:"url"`
			Name    string `json:"name"`
			Account string `json:"account"`
			Token   string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.URL == "" || body.Name == "" {
			writeErr(w, 400, 4000, "url and name required")
			return
		}
		id, err := svc.Create(r.Context(), body.URL, body.Name, body.Account, body.Token)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"id": id, "url": body.URL, "name": body.Name})
	}
}

// registryUpdateHandler edits a registry (name/account/url/enabled) and
// optionally rotates the token. An empty token keeps the stored credential.
func registryUpdateHandler(svc *registry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid registry id")
			return
		}
		var body struct {
			URL     string `json:"url"`
			Name    string `json:"name"`
			Account string `json:"account"`
			Token   string `json:"token"`
			Enabled *bool  `json:"enabled"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.URL == "" || body.Name == "" {
			writeErr(w, 400, 4000, "url and name required")
			return
		}
		// enabled 省略时保持原值（仅切换启停的前端只发 enabled）。
		enabled := true
		if body.Enabled != nil {
			enabled = *body.Enabled
		} else if cur, gerr := svc.Get(r.Context(), id); gerr == nil {
			enabled = cur.Enabled
		}
		if err := svc.Update(r.Context(), id, body.URL, body.Name, body.Account, enabled, body.Token); err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"id": id, "enabled": enabled})
	}
}

func registryDeleteHandler(svc *registry.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid registry id")
			return
		}
		if err := svc.Delete(r.Context(), id); err != nil {
			writeDomainErr(w, err)
			return
		}
		w.WriteHeader(204)
	}
}

func registryTestHandler(svc *registry.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid registry id")
			return
		}
		res, err := svc.TestConnectivity(r.Context(), id)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, res)
	}
}
