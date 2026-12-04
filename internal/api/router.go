package api

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/cliffdev/dockops/internal/agent"
	"github.com/cliffdev/dockops/internal/agentmux"
	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/cliffdev/dockops/internal/dockershim"
	"github.com/cliffdev/dockops/internal/image"
	"github.com/cliffdev/dockops/internal/monitor"
	nw "github.com/cliffdev/dockops/internal/network"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/notify"
	"github.com/cliffdev/dockops/internal/rbac"
	"github.com/cliffdev/dockops/internal/registry"
	"github.com/cliffdev/dockops/internal/role"
	"github.com/cliffdev/dockops/internal/stats"
	"github.com/cliffdev/dockops/internal/user"
	"github.com/cliffdev/dockops/internal/volume"
	"github.com/cliffdev/dockops/internal/webui"
	"github.com/cliffdev/dockops/internal/ws"
	"github.com/go-chi/chi/v5"
)

// Deps holds all service dependencies for the router.
type Deps struct {
	JWT          *auth.JWTManager
	Login        *auth.LoginService
	Confirm      *auth.ConfirmService
	Session      *auth.SessionStore
	Matrix       *rbac.RolePermMatrix
	AuditMW      *audit.AuditMiddleware
	NodeService  *node.Service
	ContainerSvc *container.Service
	ImageSvc     *image.Service
	VolumeSvc    *volume.Service
	NetworkSvc   *nw.Service
	DraftStore   container.DraftStore
	WsHub        *ws.Hub
	WsHandler    *ws.WSHandler
	MonitorSvc   *monitor.Service
	// StatsSvc provides the dashboard "vs yesterday" counters (nil → 501).
	StatsSvc    *stats.Service
	NotifySvc   *notify.Service
	UserSvc     *user.Service
	RoleSvc     *role.Service
	RegistrySvc *registry.Service
	// TOTP is the self-service 2FA enrollment service (9.4). nil disables
	// the endpoints (handlers return 501) rather than panicking.
	TOTP         *auth.TOTPService
	AuditRepo    audit.Repo
	LoginCrypto  *auth.LoginCrypto
	LoginLimiter *auth.RateLimiter
	// AgentTokenLookup fetches the stored agent token for a node (P0-7).
	AgentTokenLookup func(ctx context.Context, nodeID int64) (string, error)
	// WSTicket issues one-time websocket handshake tickets (M27). nil disables
	// the endpoint; /ws then still accepts ?token= for compatibility.
	WSTicket *auth.WSTicketStore
	// NodeHeartbeat records an agent liveness signal (H1: status online +
	// last_heartbeat_at). nil in tests that do not exercise ingestion.
	NodeHeartbeat func(ctx context.Context, nodeID int64) error
	// NodeHostReport stores the host NIC addresses reported by the agent
	// (display metadata for the node list's 主机 IP column). nil is a no-op.
	NodeHostReport func(ctx context.Context, nodeID int64, ips []string) error
	// NodeName resolves a node's display name for alert attribution (M12).
	NodeName func(ctx context.Context, nodeID int64) (string, error)
	// AgentTunnels holds live agent tunnel sessions (nil disables /agent/ws).
	AgentTunnels *agentmux.Pool
	// AgentTokensAll returns node id → stored agent token for tunnel auth
	// (constant-time compare per candidate, fail-closed on lookup error).
	AgentTokensAll func(ctx context.Context) (map[int64]string, error)
	// AgentImage is the container image referenced by the onboarding command
	// shown after node creation (empty → frontend default).
	AgentImage string
	// TrustedProxies is a comma-separated CIDR list of trusted reverse proxies;
	// X-Forwarded-For is only honored from these peers (T1.3).
	TrustedProxies string
	// 阶段十七 P0-2：告警规则/通知渠道管理（nil → 501，不 panic）。
	AlertRules     AlertRuleStore
	NotifyChannels NotifyChannelStore
	NotifySender   notify.ChannelSender
	// Cipher seals notify-channel secrets before storage (nil → 501 when a
	// secret is supplied).
	Cipher *crypto.Cipher
	// 阶段十七 P1-3：容器配置模板（nil → 501）。
	Templates container.TemplateStore
}

// sealSecretFn adapts crypto.Cipher to the channel handlers' seal function.
// A nil cipher is a wiring error surfaced at request time, not a panic.
func sealSecretFn(c *crypto.Cipher) sealFn {
	return func(plain string) ([]byte, error) {
		if c == nil {
			return nil, fmt.Errorf("cipher not configured")
		}
		return c.Seal([]byte(plain))
	}
}

// NewRouter assembles the chi router with middleware chain.
func NewRouter(deps Deps) http.Handler {
	trustedProxies = parseTrustedProxies(deps.TrustedProxies)
	// L8: audit records must not trust X-Forwarded-For unless the request
	// came through a configured proxy. Reuse the same resolver as the rest
	// of the API so both views of "client IP" agree.
	if deps.AuditMW != nil {
		deps.AuditMW.SetClientIPFunc(func(r *http.Request) string {
			return realClientIP(r, trustedProxies)
		})
	}
	r := chi.NewRouter()

	r.Use(authMiddleware(deps.JWT, deps.Session, deps.Matrix))
	r.Use(rbacMiddleware(deps.Matrix, deps.AuditMW))

	r.Route("/api/v1/auth", func(r chi.Router) {
		r.Use(bodyLimit(64 << 10)) // T1.2: login / 2FA / refresh bodies ≤ 64 KiB
		// pubkey is public — the browser needs it to encrypt passwords
		// before the first login (transport encryption, no plaintext).
		r.Get("/pubkey", pubkeyHandler(deps.LoginCrypto))
		// login rate-limited per (IP + account) to blunt credential
		// stuffing; 2FA verify shares the same limiter keyed per IP.
		r.With(loginRateLimit(deps.LoginLimiter)).Post("/login", loginHandler(deps.Login, deps.LoginCrypto, deps.AuditMW))
		r.With(loginRateLimit(deps.LoginLimiter), deps.AuditMW.Route("登录", auditAction("2FA 校验"))).Post("/login/verify", verify2FAHandler(deps.Login))
		// H16: the frontend reads role + effective permissions from the server.
		r.Get("/me", meHandler(deps.Matrix))
		r.With(deps.AuditMW.Route("登录", auditAction("刷新令牌"))).Post("/refresh", refreshHandler(deps.JWT, deps.Session, deps.Login))
		r.With(deps.AuditMW.Route("登录", auditAction("登出"))).Post("/logout", logoutHandler(deps.Session, deps.JWT))
		// 自助修改密码：只改 JWT 所属账号（不接受目标用户字段），因此不挂
		// 权限点；审计参数中的 old_password/new_password 由 audit/mask.go 脱敏。
		r.With(deps.AuditMW.Route("用户", auditAction("修改密码"))).Post("/password", changePasswordHandler(deps.UserSvc))
		// M27: 用一次性 ticket 替换 URL 里的长期 access token。
		r.Post("/ws-ticket", wsTicketHandler(deps.WSTicket))
		r.With(deps.AuditMW.Route("系统", auditAction("签发确认令牌"))).Post("/confirm", confirmHandler(deps.Confirm))
		r.Post("/confirm/verify", confirmVerifyHandler(deps.Confirm))
		// 9.4: self-service TOTP binding. Mutating routes are audited; every
		// enrollment is scoped to the authenticated user (no perm point — the
		// actor can only ever manage their own 2FA).
		r.Get("/2fa/status", twofaStatusHandler(deps.TOTP))
		r.With(deps.AuditMW.Route("用户", auditAction("开启双因素认证"))).Post("/2fa/enroll", twofaEnrollHandler(deps.TOTP))
		r.With(deps.AuditMW.Route("用户", auditAction("绑定双因素认证"))).Post("/2fa/confirm", twofaConfirmHandler(deps.TOTP))
		r.With(deps.AuditMW.Route("用户", auditAction("关闭双因素认证"))).Post("/2fa/disable", twofaDisableHandler(deps.TOTP))
	})

	r.Route("/api/v1/nodes", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", nodeListHandler(deps.NodeService, deps.MonitorSvc))
		r.With(deps.AuditMW.Route("节点", auditAction("接入节点"))).Post("/", nodeCreateHandler(deps.NodeService, deps.AgentImage))
		r.With(deps.AuditMW.Route("节点", auditAction("编辑节点"))).Put("/{id}", nodeUpdateHandler(deps.NodeService))
		r.With(deps.AuditMW.Route("节点", auditAction("测试节点连接"))).Post("/{id}/test", nodeTestHandler(deps.NodeService))
		r.With(deps.AuditMW.Route("节点", auditAction("重置接入令牌"))).Post("/{id}/rotate-token", nodeRotateTokenHandler(deps.NodeService))
		r.With(deps.AuditMW.Route("节点", auditAction("删除节点"))).Delete("/{id}", nodeDeleteHandler(deps.NodeService, deps.Confirm))
	})

	r.Route("/api/v1/containers", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", containerListHandler(deps.ContainerSvc, deps.MonitorSvc))
		r.Get("/export", containerExportHandler(deps.ContainerSvc))
		r.With(deps.AuditMW.Route("容器", auditAction("批量操作容器"))).Post("/batch", containerBatchHandler(deps.ContainerSvc, deps.Confirm))
		r.With(deps.AuditMW.Route("容器", auditAction("创建容器"))).Post("/", containerCreateHandler(deps.ContainerSvc))
		r.Get("/{nodeId}/detail/{id}/{tab}", containerDetailHandler(deps.ContainerSvc))
		// 阶段十八：容器级指标历史（026 落库 + 桶聚合），只读。
		r.Get("/{nodeId}/{id}/metrics", containerMetricsHandler(deps.MonitorSvc, deps.NodeService))
		r.With(deps.AuditMW.Route("容器", containerActionAudit)).Post("/{nodeId}/{id}/{action}", containerActionHandler(deps.ContainerSvc, deps.Confirm))
		r.With(deps.AuditMW.Route("容器", auditAction("删除容器"))).Delete("/{nodeId}/{id}", containerRemoveHandler(deps.ContainerSvc, deps.Confirm))
		// 阶段十七 P0-4：容器文件下载（GET，tar 流）与上传（POST，tar 体）。
		// 上传体上限 64 MiB，与镜像上传一致；下载在 handler 内流式转发。
		r.With(bodyLimit(64<<20), deps.AuditMW.Route("容器", auditAction("上传容器文件"))).Post("/{nodeId}/{id}/files", containerFileUploadHandler(deps.ContainerSvc))
		r.Get("/{nodeId}/{id}/files", containerFileDownloadHandler(deps.ContainerSvc))
	})

	r.Route("/api/v1/images", func(r chi.Router) {
		r.Get("/", imageListHandler(deps.ImageSvc))
		r.With(bodyLimit(1<<20), deps.AuditMW.Route("镜像", auditAction("拉取镜像"))).Post("/pull", imagePullHandler(deps.ImageSvc, deps.WsHub))
		r.With(bodyLimit(64<<20), deps.AuditMW.Route("镜像", auditAction("上传镜像"))).Post("/load", imageLoadHandler(deps.ImageSvc))
		r.With(deps.AuditMW.Route("镜像", auditAction("删除镜像"))).Delete("/", imageRemoveHandler(deps.ImageSvc, deps.Confirm))
		r.With(deps.AuditMW.Route("镜像", auditAction("删除镜像"))).Delete("/{ref}", imageRemoveHandler(deps.ImageSvc, deps.Confirm))
	})

	r.Route("/api/v1/volumes", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", volumeListHandler(deps.VolumeSvc))
		r.With(deps.AuditMW.Route("数据卷", auditAction("创建数据卷"))).Post("/", volumeCreateHandler(deps.VolumeSvc))
		r.Get("/{name}/detail", volumeDetailHandler(deps.VolumeSvc))
		r.With(deps.AuditMW.Route("数据卷", auditAction("导出卷数据备份"))).Get("/{name}/export", volumeExportHandler(deps.VolumeSvc))
		r.With(deps.AuditMW.Route("数据卷", auditAction("删除数据卷"))).Delete("/{name}", volumeDeleteHandler(deps.VolumeSvc, deps.Confirm))
	})

	r.Route("/api/v1/networks", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", networkListHandler(deps.NetworkSvc))
		r.With(deps.AuditMW.Route("网络", auditAction("创建网络"))).Post("/", networkCreateHandler(deps.NetworkSvc))
		r.Get("/{name}", networkDetailHandler(deps.NetworkSvc))
		r.With(deps.AuditMW.Route("网络", auditAction("删除网络"))).Delete("/{name}", networkDeleteHandler(deps.NetworkSvc, deps.Confirm))
	})

	// 阶段十七 P0-2：告警规则与通知渠道（设置页「告警与通知」）。
	r.Route("/api/v1/alert-rules", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", alertRuleListHandler(deps.AlertRules))
		r.With(deps.AuditMW.Route("系统", auditAction("新增告警规则"))).Post("/", alertRuleCreateHandler(deps.AlertRules))
		r.With(deps.AuditMW.Route("系统", auditAction("编辑告警规则"))).Put("/{id}", alertRuleUpdateHandler(deps.AlertRules))
		r.With(deps.AuditMW.Route("系统", auditAction("删除告警规则"))).Delete("/{id}", alertRuleDeleteHandler(deps.AlertRules, deps.Confirm))
	})
	r.Route("/api/v1/notify-channels", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", notifyChannelListHandler(deps.NotifyChannels))
		r.With(deps.AuditMW.Route("系统", auditAction("新增通知渠道"))).Post("/", notifyChannelCreateHandler(deps.NotifyChannels, sealSecretFn(deps.Cipher)))
		r.With(deps.AuditMW.Route("系统", auditAction("编辑通知渠道"))).Put("/{id}", notifyChannelUpdateHandler(deps.NotifyChannels, sealSecretFn(deps.Cipher)))
		r.With(deps.AuditMW.Route("系统", auditAction("删除通知渠道"))).Delete("/{id}", notifyChannelDeleteHandler(deps.NotifyChannels, deps.Confirm))
		r.With(deps.AuditMW.Route("系统", auditAction("测试通知渠道"))).Post("/{id}/test", notifyChannelTestHandler(deps.NotifyChannels, deps.NotifySender))
	})

	r.Route("/api/v1/drafts", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.With(deps.AuditMW.Route("草稿", auditAction("保存草稿"))).Put("/", draftSaveHandler(deps.DraftStore))
		r.Get("/", draftListHandler(deps.DraftStore))
		r.With(deps.AuditMW.Route("草稿", auditAction("删除草稿"))).Delete("/{id}", draftDeleteHandler(deps.DraftStore))
	})

	// 阶段十七 P1-3：容器配置模板（单容器配置复用，不涉及编排）。
	r.Route("/api/v1/templates", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", templateListHandler(deps.Templates))
		r.With(deps.AuditMW.Route("容器", auditAction("保存容器模板"))).Post("/", templateSaveHandler(deps.Templates))
		r.With(deps.AuditMW.Route("容器", auditAction("删除容器模板"))).Delete("/{id}", templateDeleteHandler(deps.Templates, deps.Confirm))
	})

	// Global search (P1遗留补齐 — todo.md 1.8)
	r.Get("/api/v1/search", searchHandler(deps.Matrix, deps.NodeService, deps.ContainerSvc, deps.ImageSvc))

	// Audit query (P3 全量化 — 详设 §3): four-dimension filtering over
	// pgx; export streams CSV (audit:export permission-gated).
	r.Get("/api/v1/audit", auditListHandler(deps.AuditRepo))
	r.Get("/api/v1/audit/export", auditExportHandler(deps.AuditRepo))

	// WebSocket endpoint (auth via ?token=)
	r.Get("/ws", deps.WsHandler.ServeHTTP)

	// Monitor (P3 §3.2)
	r.Route("/api/v1/monitor", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", monitorHandler(deps.MonitorSvc, deps.NodeService))
		r.Get("/top", monitorTopHandler(deps.MonitorSvc))
		r.Post("/snapshot/export", monitorExportHandler(deps.MonitorSvc))
	})

	// Dashboard counters with a 24h baseline (stats snapshot loop).
	r.Get("/api/v1/stats/overview", statsOverviewHandler(deps.StatsSvc))

	// Notifications (P3 §3.3)
	r.Route("/api/v1/notifications", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", notifyListHandler(deps.NotifySvc))
		r.Post("/read", notifyMarkReadHandler(deps.NotifySvc))
		r.Post("/read-all", notifyMarkAllReadHandler(deps.NotifySvc))
		r.Get("/unread-count", notifyUnreadCountHandler(deps.NotifySvc))
	})

	// Agent ingestion (P3 §3.1) — token-authenticated, bypasses JWT.
	// agentTokenAuth compares the Bearer token against the stored per-node
	// token (P0-7: lookup + constant-time compare, not length check).
	r.With(bodyLimit(1<<20), agentTokenAuth(deps.AgentTokenLookup)).Post("/api/v1/nodes/{id}/metrics", agentMetricsHandler(deps.MonitorSvc, deps.NotifySvc, deps.WsHub, deps.NodeHeartbeat, deps.NodeName, deps.NodeHostReport))
	r.With(bodyLimit(1<<20), agentTokenAuth(deps.AgentTokenLookup)).Post("/api/v1/nodes/{id}/capabilities", agentCapabilitiesHandler)

	// Agent control-plane tunnel: the agent keeps one outbound websocket
	// open (Bearer agent token); Docker API streams are multiplexed over it.
	// nil pool = disabled (fail closed).
	r.Get("/api/v1/agent/ws", agentWSHandler(deps.AgentTunnels, deps.AgentTokensAll, deps.NodeHeartbeat))

	// Settings (P1 §3.9): users / roles / registries — all real CRUD.
	r.Route("/api/v1/users", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", userListHandler(deps.UserSvc))
		r.With(deps.AuditMW.Route("用户", auditAction("新建用户"))).Post("/", userCreateHandler(deps.UserSvc, deps.RoleSvc))
		r.With(deps.AuditMW.Route("用户", auditAction("编辑用户"))).Put("/{id}", userUpdateHandler(deps.UserSvc, deps.Session, deps.RoleSvc))
		r.With(deps.AuditMW.Route("用户", auditAction("删除用户"))).Delete("/{id}", userDeleteHandler(deps.UserSvc, deps.Session, deps.Confirm))
		r.With(deps.AuditMW.Route("用户", auditAction("重置密码"))).Post("/{id}/password", userResetPasswordHandler(deps.UserSvc, deps.Confirm))
	})
	// Permission registry for the settings matrix (module groups + Chinese labels).
	r.Route("/api/v1/permissions", func(r chi.Router) {
		r.Get("/", permissionsHandler())
	})
	r.Route("/api/v1/roles", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", roleListHandler(deps.RoleSvc))
		r.With(deps.AuditMW.Route("角色", auditAction("新建角色"))).Post("/", roleCreateHandler(deps.RoleSvc))
		r.With(deps.AuditMW.Route("角色", auditAction("编辑角色"))).Put("/{id}", roleUpdateHandler(deps.RoleSvc))
		r.With(deps.AuditMW.Route("角色", auditAction("删除角色"))).Delete("/{id}", roleDeleteHandler(deps.RoleSvc, deps.Confirm))
		r.Get("/{id}/perms", roleGetPermsHandler(deps.RoleSvc))
		r.With(deps.AuditMW.Route("角色", auditAction("修改角色权限矩阵"))).Put("/{id}/perms", roleSetPermsHandler(deps.RoleSvc, deps.Confirm))
	})
	r.Route("/api/v1/registries", func(r chi.Router) {
		r.Use(bodyLimit(1 << 20))
		r.Get("/", registryListHandler(deps.RegistrySvc))
		r.With(deps.AuditMW.Route("仓库", auditAction("接入仓库"))).Post("/", registryCreateHandler(deps.RegistrySvc))
		r.With(deps.AuditMW.Route("仓库", auditAction("编辑仓库"))).Put("/{id}", registryUpdateHandler(deps.RegistrySvc))
		r.With(deps.AuditMW.Route("仓库", auditAction("删除仓库"))).Delete("/{id}", registryDeleteHandler(deps.RegistrySvc, deps.Confirm))
		r.With(deps.AuditMW.Route("仓库", auditAction("测试仓库连通性"))).Post("/{id}/test", registryTestHandler(deps.RegistrySvc))
	})

	r.Get("/health", healthHandler)

	// H18: single binary serves the built Vue SPA with history fallback.
	r.NotFound(webui.Handler().ServeHTTP)

	return r
}

// ─── helpers ───

// auditAction builds an audit description from a static prefix plus the
// first path parameter present (id/name/ref), e.g. "删除节点 7".
func auditAction(prefix string) func(*http.Request) string {
	return func(r *http.Request) string {
		for _, key := range []string{"id", "name", "ref"} {
			if v := chi.URLParam(r, key); v != "" {
				return prefix + " " + v
			}
		}
		return prefix
	}
}

// containerActionAudit describes POST /containers/{nodeId}/{id}/{action}.
func containerActionAudit(r *http.Request) string {
	action := chi.URLParam(r, "action")
	id := chi.URLParam(r, "id")
	if action == "" {
		return "容器操作 " + id
	}
	return action + " 容器 " + id
}

func healthHandler(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, map[string]string{"status": "ok"})
}

// writeInternalErr 记录真实错误，客户端只看到通用文案（L6）。
// 500 响应里直接回 err.Error() 会泄漏 SQL、文件路径、内网地址等信息。
func writeInternalErr(w http.ResponseWriter, err error) {
	log.Printf("internal error: %v", err)
	writeErr(w, 500, 5000, "internal server error")
}

// writeDomainErr 是 handler 的统一出口：领域错误走 errToStatus 映射，
// 未识别的错误按 500 脱敏处理（L6），既保留 4xx 语义又不泄漏内部细节。
func writeDomainErr(w http.ResponseWriter, err error) {
	st, code := errToStatus(err)
	if st >= 500 {
		writeInternalErr(w, err)
		return
	}
	writeErr(w, st, code, err.Error())
}

func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("writeJSON encode error: %v", err)
	}
}

func writeErr(w http.ResponseWriter, status int, code int, msg string) {
	writeJSON(w, status, map[string]interface{}{"code": code, "error": msg})
}

// errToStatus maps domain errors to HTTP status + business codes.
func errToStatus(err error) (int, int) {
	msg := err.Error()
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials), errors.Is(err, auth.ErrChallengeExpired):
		return 401, 4001 // invalid credentials / expired 2FA challenge
	case errors.Is(err, auth.ErrUserDisabled):
		return 403, 4002 // account disabled
	case errors.Is(err, auth.ErrInvalid2FA):
		return 401, 4006 // wrong 2FA code (distinct from RBAC 4003, L7)
	case errors.Is(err, rbac.ErrForbidden):
		return 403, 4003
	case errors.Is(err, rbac.ErrEnvIsolated):
		return 503, 5031
	case errors.Is(err, role.ErrCodeExists), errors.Is(err, role.ErrNameExists):
		return 409, 4093 // role code/name conflict
	case errors.Is(err, role.ErrInvalidCode):
		return 422, 4225 // invalid role code format
	case errors.Is(err, role.ErrBuiltinCodeImmutable), errors.Is(err, role.ErrDeleteBuiltin):
		return 422, 4226 // builtin role is locked
	case errors.Is(err, role.ErrRoleNotFound):
		return 404, 4004
	case errors.Is(err, dockershim.ErrImageInUse), errors.Is(err, image.ErrImageInUse):
		return 409, 4090
	case errors.Is(err, image.ErrInvalidImage):
		return 400, 4000 // not a loadable image tar (Docker streams this as 200)
	case errors.Is(err, volume.ErrVolumeInUse):
		return 409, 4091
	case errors.Is(err, dockershim.ErrExportNoImage):
		return 503, 5033 // 节点无本地镜像可作临时容器基础，先 pull 后重试
	case errors.Is(err, nw.ErrNetworkInUse):
		return 409, 4092
	case errors.Is(err, container.ErrDraftNotFound), errors.Is(err, node.ErrNodeNotFound), errors.Is(err, user.ErrUserNotFound):
		return 404, 4004
	case errors.Is(err, container.ErrDraftForbidden):
		return 403, 4003
	case errors.Is(err, user.ErrEmailExists):
		return 409, 4094
	case errors.Is(err, user.ErrPasswordWeak), errors.Is(err, user.ErrPasswordTooLong),
		errors.Is(err, user.ErrInvalidProfile):
		return 422, 4227
	case errors.Is(err, user.ErrCannotDeleteSelf):
		return 422, 4226
	case errors.Is(err, user.ErrCannotDeleteAdmin), errors.Is(err, user.ErrAdminProtected):
		return 422, 4229 // 系统管理员账号受保护（不可删/不可停用降级）
	case errors.Is(err, role.ErrAdminPermsLocked):
		return 422, 4226 // 系统管理员角色权限矩阵锁定
	case errors.Is(err, role.ErrUnknownPerm):
		return 422, 4228
	case errors.Is(err, role.ErrInvalidEnvScope):
		return 422, 4220
	case errors.Is(err, container.ErrBadPath):
		return 422, 4220 // 容器文件路径非法（非绝对路径或含 ..）
	case errors.Is(err, notify.ErrNameExists):
		return 409, 4095 // 告警规则/通知渠道名称冲突
	case errors.Is(err, container.ErrTemplateNotFound):
		return 404, 4004
	case errors.Is(err, agentmux.ErrNodeNotConnected):
		return 503, 5003
	case strings.Contains(msg, "port conflict"):
		return 422, 4220
	case strings.Contains(msg, "env isolated"):
		return 503, 5031
	case strings.Contains(msg, "not found"):
		return 404, 4004
	default:
		return 500, 5000
	}
}

// ─── auth middleware ───

func authMiddleware(jwt *auth.JWTManager, sessions *auth.SessionStore, matrix *rbac.RolePermMatrix) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			path := r.URL.Path
			// H18: everything outside /api and /ws is the embedded SPA
			// (public: the browser must load the app before logging in).
			if !strings.HasPrefix(path, "/api/") && path != "/ws" {
				next.ServeHTTP(w, r)
				return
			}
			if path == "/api/v1/auth/login" || path == "/api/v1/auth/login/verify" ||
				path == "/api/v1/auth/pubkey" ||
				path == "/api/v1/auth/refresh" ||
				path == "/api/v1/auth/logout" || path == "/health" ||
				path == "/ws" || path == "/api/v1/agent/ws" ||
				// agent ingestion is token-authenticated (JWT bypass by design)
				(strings.HasPrefix(path, "/api/v1/nodes/") &&
					(strings.HasSuffix(path, "/metrics") || strings.HasSuffix(path, "/capabilities"))) {
				next.ServeHTTP(w, r)
				return
			}

			header := r.Header.Get("Authorization")
			if len(header) < 8 || header[:7] != "Bearer " {
				writeJSON(w, 401, map[string]string{"error": "missing or invalid authorization header"})
				return
			}
			tokenStr := header[7:]

			claims, err := jwt.Verify(tokenStr)
			if err != nil {
				writeJSON(w, 401, map[string]string{"error": "invalid or expired token"})
				return
			}
			// Refresh tokens are long-lived credentials for /auth/refresh
			// only — they must never authenticate API requests (C6).
			if claims.Type != auth.TokenTypeAccess {
				writeJSON(w, 401, map[string]string{"error": auth.ErrAccessTokenRequired.Error()})
				return
			}
			if sessions != nil && sessions.IsRevoked(claims.ID) {
				writeJSON(w, 401, map[string]string{"error": "token revoked"})
				return
			}

			ctx := context.WithValue(r.Context(), auth.UserContextKey, claims)
			// H8: publish the actor for audit records (user_id/actor_name).
			ctx = audit.SetActor(ctx, claims.UserID, claims.Username)
			// H17: env-scoped roles only see/operate their environment.
			// T4.4: prefer the stable role code (persisted env_scope lives in
			// envsByCode after reloadMatrix); fall back to role name for
			// legacy tokens without rcode.
			if matrix != nil {
				envScope := matrix.RoleEnvByCode(claims.RoleCode)
				if envScope == "" {
					envScope = matrix.RoleEnv(claims.Role)
				}
				ctx = rbac.WithEnvScope(ctx, envScope)
			}
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// ─── RBAC middleware (per-route perm map) ───

func rbacMiddleware(matrix *rbac.RolePermMatrix, auditMW *audit.AuditMiddleware) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			perm, ok := requestPermission(r)
			if !ok || perm == "" {
				next.ServeHTTP(w, r)
				return
			}

			claims := r.Context().Value(auth.UserContextKey).(*auth.Claims)
			// T2.4 Part B: prefer the stable role code (survives renames);
			// fall back to the role name for legacy tokens without rcode.
			if claims.RoleCode != "" && matrix.HasByCode(claims.RoleCode, perm) {
				next.ServeHTTP(w, r)
				return
			}
			if !matrix.Has(claims.Role, perm) {
				// 阶段十七：越权探测也必须留痕（全量审计承诺）。
				auditMW.RecordDenial(r, perm, "role lacks permission")
				writeJSON(w, 403, map[string]interface{}{"code": 4003, "error": "forbidden"})
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func methodAndPath(r *http.Request) (string, string) {
	return r.Method, r.URL.Path
}

// routePerm resolves method+path to a permission point.
// Supports chi route patterns ({id}, {name}, {ref}, {tab}, {action}).
func routePerm(method, path string) (perm string, m string, p string, ok bool) {
	m, p = methodAndPathShim(method, path)
	routes := []struct {
		pat, perm string
	}{
		{"GET /api/v1/nodes/", "nodes:view"},
		{"POST /api/v1/nodes/", "nodes:edit"},
		{"PUT /api/v1/nodes/{id}", "nodes:edit"},
		{"DELETE /api/v1/nodes/{id}", "nodes:delete"},
		{"POST /api/v1/nodes/{id}/test", "nodes:test"},
		{"POST /api/v1/nodes/{id}/rotate-token", "nodes:edit"},
		{"GET /api/v1/containers/", "containers:view"},
		{"POST /api/v1/containers/", "containers:create"},
		{"POST /api/v1/containers/batch", "containers:start"},
		{"GET /api/v1/containers/export", "containers:view"},
		// files 必须在 {action} 通配之前：POST /{nodeId}/{id}/files 会被
		// 顺序匹配截为 action=files（错误映射到 containers:start）。
		{"GET /api/v1/containers/{nodeId}/{id}/files", "containers:files"},
		{"POST /api/v1/containers/{nodeId}/{id}/files", "containers:files"},
		{"GET /api/v1/containers/{nodeId}/{id}/metrics", "containers:view"},
		{"POST /api/v1/containers/{nodeId}/{id}/{action}", "containers:start"},
		{"DELETE /api/v1/containers/{nodeId}/{id}", "containers:delete"},
		{"GET /api/v1/containers/{nodeId}/detail/{id}/{tab}", "containers:view"},
		{"GET /api/v1/images/", "images:view"},
		{"POST /api/v1/images/pull", "images:pull"},
		{"POST /api/v1/images/load", "images:upload"},
		{"DELETE /api/v1/images/{ref}", "images:delete"},
		{"DELETE /api/v1/images", "images:delete"},
		{"GET /api/v1/volumes/", "volumes:view"},
		{"POST /api/v1/volumes/", "volumes:create"},
		{"GET /api/v1/volumes/{name}/detail", "volumes:view"},
		{"GET /api/v1/volumes/{name}/export", "volumes:view"},
		{"DELETE /api/v1/volumes/{name}", "volumes:delete"},
		{"GET /api/v1/networks/", "networks:view"},
		{"POST /api/v1/networks/", "networks:create"},
		{"GET /api/v1/networks/{name}", "networks:view"},
		{"DELETE /api/v1/networks/{name}", "networks:delete"},
		{"GET /api/v1/monitor/", "monitor:view"},
		{"GET /api/v1/monitor/top", "monitor:view"},
		{"GET /api/v1/stats/overview", "monitor:view"},
		{"POST /api/v1/monitor/snapshot/export", "monitor:view"},
		{"GET /api/v1/notifications/", "monitor:view"},
		{"POST /api/v1/notifications/read", "monitor:view"},
		{"POST /api/v1/notifications/read-all", "monitor:view"},
		{"GET /api/v1/notifications/unread-count", "monitor:view"},
		{"GET /api/v1/alert-rules", "notifications:manage"},
		{"POST /api/v1/alert-rules", "notifications:manage"},
		{"PUT /api/v1/alert-rules/{id}", "notifications:manage"},
		{"DELETE /api/v1/alert-rules/{id}", "notifications:manage"},
		{"GET /api/v1/notify-channels", "notifications:manage"},
		{"POST /api/v1/notify-channels", "notifications:manage"},
		{"PUT /api/v1/notify-channels/{id}", "notifications:manage"},
		{"DELETE /api/v1/notify-channels/{id}", "notifications:manage"},
		{"POST /api/v1/notify-channels/{id}/test", "notifications:manage"},
		{"GET /api/v1/templates", "containers:view"},
		{"POST /api/v1/templates", "containers:create"},
		{"DELETE /api/v1/templates/{id}", "containers:create"},
		{"GET /api/v1/drafts", "containers:view"},
		{"PUT /api/v1/drafts", "containers:create"},
		{"DELETE /api/v1/drafts/{id}", "containers:create"},
		{"GET /api/v1/audit", "audit:view"},
		{"GET /api/v1/audit/export", "audit:export"},
		{"GET /api/v1/users", "settings:admin"},
		{"POST /api/v1/users", "settings:admin"},
		{"PUT /api/v1/users/{id}", "settings:admin"},
		{"DELETE /api/v1/users/{id}", "settings:admin"},
		{"POST /api/v1/users/{id}/password", "settings:admin"},
		{"GET /api/v1/permissions", "settings:admin"},
		{"GET /api/v1/roles", "settings:admin"},
		{"POST /api/v1/roles", "settings:admin"},
		{"PUT /api/v1/roles/{id}", "settings:admin"},
		{"DELETE /api/v1/roles/{id}", "settings:admin"},
		{"GET /api/v1/roles/{id}/perms", "settings:admin"},
		{"PUT /api/v1/roles/{id}/perms", "settings:admin"},
		{"GET /api/v1/registries", "settings:admin"},
		{"POST /api/v1/registries", "settings:admin"},
		{"PUT /api/v1/registries/{id}", "settings:admin"},
		{"DELETE /api/v1/registries/{id}", "settings:admin"},
		{"POST /api/v1/registries/{id}/test", "settings:admin"},
		// 自助修改密码：登录态即可（空权限点 = 不经过 RBAC 拦截），
		// handler 只操作 JWT 所属用户，不能越权改他人密码。
		{"POST /api/v1/auth/password", ""},
		{"GET /ws", ""},
	}
	for _, rt := range routes {
		if patMatch(rt.pat, m, p) {
			perm := rt.perm
			// H5: the action segment decides the permission. Mapping every
			// action to containers:start let start-only roles delete
			// containers via action=remove.
			if rt.pat == "POST /api/v1/containers/{nodeId}/{id}/{action}" {
				perm = actionPermission(lastSegment(p))
			}
			return perm, m, p, true
		}
	}
	return "", m, p, false
}

// actionPermission maps a container action to its permission point.
func actionPermission(action string) string {
	if action == "remove" {
		return "containers:delete"
	}
	return "containers:start"
}

func lastSegment(path string) string {
	trimmed := strings.Trim(path, "/")
	if i := strings.LastIndex(trimmed, "/"); i >= 0 {
		return trimmed[i+1:]
	}
	return trimmed
}

// requestPermission resolves the permission for a request, peeking the batch
// body because its action travels in JSON (H5).
func requestPermission(r *http.Request) (string, bool) {
	perm, _, _, ok := routePerm(r.Method, r.URL.Path)
	if ok && r.Method == http.MethodPost && strings.TrimSuffix(r.URL.Path, "/") == "/api/v1/containers/batch" {
		perm = actionPermission(peekBatchAction(r))
	}
	return perm, ok
}

// peekBatchAction reads {"action":"…"} from the body and rewinds it so the
// handler still sees the full payload.
func peekBatchAction(r *http.Request) string {
	if r.Body == nil {
		return ""
	}
	raw, err := io.ReadAll(r.Body)
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(raw))
	if err != nil {
		return ""
	}
	var body struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return ""
	}
	return body.Action
}

func methodAndPathShim(method, path string) (string, string) { return method, path }

func patMatch(pat, method, path string) bool {
	pp := strings.SplitN(pat, " ", 2)
	if len(pp) != 2 || pp[0] != method {
		return false
	}
	return pathPatternMatch(pp[1], path)
}

// pathPatternMatch matches /api/.../{var} segments against concrete paths.
func pathPatternMatch(pattern, path string) bool {
	segP := strings.Split(strings.Trim(pattern, "/"), "/")
	segX := strings.Split(strings.Trim(path, "/"), "/")
	if len(segP) != len(segX) {
		return false
	}
	for i := range segP {
		if strings.HasPrefix(segP[i], "{") && strings.HasSuffix(segP[i], "}") {
			continue // wildcard segment
		}
		if segP[i] != segX[i] {
			return false
		}
	}
	return true
}

// ─── node handlers ───

// writeItems serializes a slice, converting nil slices to empty arrays so
// the frontend receives [] instead of null (avoids computed-filter crashes).
func writeItems[T any](w http.ResponseWriter, code int, items []T) {
	if items == nil {
		items = []T{}
	}
	writeJSON(w, code, items)
}

// statsOverviewHandler serves the dashboard counters plus the 24h baseline.
// previous is null until the snapshot loop has a day of history; the UI then
// hides the trend row instead of showing a fake "持平".
//
// 快照是全局计数（后台循环没有调用者身份，采集全部环境）。环境受限角色
// 看到的本页计数是过滤后的子集，用它比全局基线会得出错误的同比，所以这类
// 调用只返回 current，previous 保持 null（前端隐藏趋势行）。
func statsOverviewHandler(svc *stats.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeErr(w, 501, 5001, "stats service unavailable")
			return
		}
		// 计数要逐节点 fan-out，给一个上限，避免隧道卡死把页面请求拖住。
		ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
		defer cancel()
		ov, err := svc.Overview(ctx)
		if err != nil {
			// 采集失败（节点不可达）优先报 503，页面按「暂无数据」处理。
			writeErr(w, 503, 5030, "counters unavailable: "+err.Error())
			return
		}
		if rbac.EnvScope(r.Context()) != "" {
			ov.Previous = nil
			ov.PreviousAt = nil
		}
		writeJSON(w, 200, ov)
	}
}

// nodeListItem decorates the persisted node record with the latest in-memory
// metrics sample. cpu/memu/disk 是实时值，不落库（平台不缓存 Docker 真实
// 状态）；节点列表是概览「节点资源状态」环图的数据来源。
type nodeListItem struct {
	*node.Node
	CPU  float64 `json:"cpu"`
	Memu float64 `json:"memu"`
	Disk float64 `json:"disk"`
}

// pct1 rounds a percentage to one decimal, matching the agent's CPU precision.
func pct1(part, total uint64) float64 {
	if total == 0 {
		return 0
	}
	return math.Round(float64(part)/float64(total)*1000) / 10
}

func nodeListHandler(svc *node.Service, mon *monitor.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodes, err := svc.List(r.Context(), r.URL.Query().Get("env"), r.URL.Query().Get("kw"))
		if err != nil {
			writeJSON(w, 500, map[string]string{"error": err.Error()})
			return
		}
		// 阶段十七 P1-2：按标签筛选（标签数量小，内存过滤即可；@> 索引供
		// 后续 SQL 侧筛选使用）。
		if label := strings.TrimSpace(r.URL.Query().Get("label")); label != "" {
			filtered := nodes[:0]
			for _, n := range nodes {
				for _, l := range n.Labels {
					if l == label {
						filtered = append(filtered, n)
						break
					}
				}
			}
			nodes = filtered
		}
		// H17: hide nodes outside the caller's environment scope.
		if scope := rbac.EnvScope(r.Context()); scope != "" {
			filtered := nodes[:0]
			for _, n := range nodes {
				if rbac.EnvAllowed(scope, n.Env) {
					filtered = append(filtered, n)
				}
			}
			nodes = filtered
		}
		items := make([]nodeListItem, 0, len(nodes))
		for _, n := range nodes {
			item := nodeListItem{Node: n}
			if mon != nil {
				if p, ok := mon.Latest(n.ID); ok {
					item.CPU = p.CPU
					item.Memu = pct1(p.MemUsed, p.MemTotal)
					item.Disk = pct1(p.DiskUsed, p.DiskTotal)
				}
			}
			items = append(items, item)
		}
		writeItems(w, 200, items)
	}
}

// nodeRequest is the onboarding/edit payload. Node connection is agent-only:
// no host/SSH credentials are ever supplied by users; the agent reports its
// source address on connect.
type nodeRequest struct {
	Name    string   `json:"name"`
	Env     string   `json:"env"`
	RoleTag string   `json:"role_tag"`
	Note    string   `json:"note"`
	Labels  []string `json:"labels"`
}

var nameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9-]{1,31}$`)

func validateNodeRequest(req *nodeRequest) error {
	if !nameRe.MatchString(req.Name) {
		return fmt.Errorf("节点名称须为 2-32 位字母/数字/连字符（字母开头）")
	}
	if req.Env != "prod" && req.Env != "staging" && req.Env != "dev" {
		return fmt.Errorf("环境须为 prod/staging/dev")
	}
	if len(req.Labels) > 10 {
		return fmt.Errorf("标签最多 10 个")
	}
	seen := map[string]bool{}
	for _, l := range req.Labels {
		l = strings.TrimSpace(l)
		if l == "" || len(l) > 32 {
			return fmt.Errorf("标签须为 1-32 个字符")
		}
		if seen[l] {
			return fmt.Errorf("标签 %q 重复", l)
		}
		seen[l] = true
	}
	return nil
}

func nodeCreateHandler(svc *node.Service, agentImage string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req nodeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		if err := validateNodeRequest(&req); err != nil {
			writeErr(w, 422, 4223, err.Error())
			return
		}
		n := &node.Node{
			Name: req.Name, Env: req.Env,
			RoleTag: req.RoleTag, Note: req.Note, Labels: req.Labels,
		}
		token, err := svc.Onboard(r.Context(), n)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 201, map[string]interface{}{
			"id": n.ID, "name": n.Name, "env": n.Env,
			"token": token, // one-time display; the agent container mounts it
			"image": agentImage,
		})
	}
}

func nodeUpdateHandler(svc *node.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		var req nodeRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		if err := validateNodeRequest(&req); err != nil {
			writeErr(w, 422, 4223, err.Error())
			return
		}
		n := &node.Node{
			ID: id, Name: req.Name, Env: req.Env,
			RoleTag: req.RoleTag, Note: req.Note, Labels: req.Labels,
		}
		if err := svc.EditNode(r.Context(), id, n); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "updated"})
	}
}

func nodeTestHandler(svc *node.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		online, derr := func() (bool, error) {
			ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
			defer cancel()
			if err := svc.Ping(ctx, id); err != nil {
				return false, err
			}
			return true, nil
		}()
		if derr != nil {
			writeJSON(w, 200, map[string]interface{}{
				"online": false, "error": derr.Error(),
			})
			return
		}
		// 连接刚被验证可用，顺便把引擎规格（docker/os/核数/内存）落库；
		// 采集失败不影响测试结论（后台补采循环会再试）。
		if online {
			fctx, fcancel := context.WithTimeout(r.Context(), 8*time.Second)
			_ = svc.RefreshFacts(fctx, id)
			fcancel()
		}
		writeJSON(w, 200, map[string]bool{"online": online})
	}
}

func nodeDeleteHandler(svc *node.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		// sensitive op: confirmation token required (design 1.2/9.6)
		if !requireConfirm(w, r, confirm) {
			return
		}
		if err := svc.Remove(r.Context(), id); err != nil {
			writeDomainErr(w, err)
			return
		}
		w.WriteHeader(204)
	}
}

// ─── container handlers ───

func containerListHandler(svc *container.Service, monitorSvc *monitor.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		perPage, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		res, err := svc.List(r.Context(), container.ListFilter{
			Kw:      r.URL.Query().Get("kw"),
			Node:    r.URL.Query().Get("node"),
			Status:  r.URL.Query().Get("status"),
			Page:    page,
			PerPage: perPage,
		})
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		// phase 4.2: fill real CPU/mem percentages from the stats channel
		// (previously CPUPct/MemPct were never assigned → always 0%).
		if monitorSvc != nil {
			for i := range res.Items {
				if stat, ok := monitorSvc.LatestContainerStat(res.Items[i].NodeID, res.Items[i].ID); ok {
					res.Items[i].CPUPct = stat.CPU
					if stat.MemLimit > 0 {
						res.Items[i].MemPct = float64(stat.MemUsage) / float64(stat.MemLimit) * 100
					}
				}
			}
		}
		writeJSON(w, 200, res)
	}
}

func containerExportHandler(svc *container.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		filename := fmt.Sprintf("dockops-containers-%s.csv", nowStamp())
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		if err := svc.ExportCSV(r.Context(), container.ListFilter{
			Kw:     r.URL.Query().Get("kw"),
			Node:   r.URL.Query().Get("node"),
			Status: r.URL.Query().Get("status"),
			Page:   -1, // export ignores pagination
		}, w); err != nil {
			writeDomainErr(w, err)
			return
		}
	}
}

func containerBatchHandler(svc *container.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			IDs    []container.BatchItem `json:"ids"`
			Action string                `json:"action"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeErr(w, 400, 4000, "invalid body")
			return
		}
		if len(body.IDs) == 0 {
			writeErr(w, 400, 4000, "ids required")
			return
		}
		results := make([]container.BatchResult, len(body.IDs))
		isDelete := body.Action == "remove"
		uid := userIDFrom(r)
		var validItems []container.BatchItem
		var validIdx []int
		for i, it := range body.IDs {
			if isDelete && (it.ConfirmToken == "" || !confirm.Verify(it.ConfirmToken, uid)) {
				results[i] = container.BatchResult{ID: it.ID, NodeID: it.NodeID, Action: body.Action, OK: false, Err: "confirmation token required"}
				continue
			}
			validItems = append(validItems, it)
			validIdx = append(validIdx, i)
		}
		if len(validItems) > 0 {
			vr := svc.Batch(r.Context(), validItems, body.Action)
			for j, res := range vr {
				results[validIdx[j]] = res
			}
		}
		writeJSON(w, 200, map[string]interface{}{"results": results})
	}
}

func containerCreateHandler(svc *container.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			DraftID int64 `json:"draft_id"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		uid := userIDFrom(r)
		id, nodeID, err := svc.Create(r.Context(), body.DraftID, uid)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 201, map[string]interface{}{"id": id, "node_id": nodeID})
	}
}

func containerActionHandler(svc *container.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		action := chi.URLParam(r, "action")
		if action == "remove" && !requireConfirm(w, r, confirm) {
			return
		}
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "nodeId"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		if err := svc.Action(r.Context(), nodeID, chi.URLParam(r, "id"), action); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	}
}

func containerRemoveHandler(svc *container.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "nodeId"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		if err := svc.Remove(r.Context(), nodeID, chi.URLParam(r, "id"), true); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		w.WriteHeader(204)
	}
}

func containerDetailHandler(svc *container.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "nodeId"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		st, err := svc.Detail(r.Context(), nodeID, chi.URLParam(r, "id"), chi.URLParam(r, "tab"))
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, st)
	}
}

// containerFileDownloadHandler streams a path from the container as a tar
// archive (阶段十七 P0-4). path 是必填 query；非法路径 422/4220，跨环境
// 503/5031（service 层 assertNodeEnv）。
func containerFileDownloadHandler(svc *container.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "nodeId"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		path := r.URL.Query().Get("path")
		if path == "" {
			writeErr(w, 400, 4000, "path query required")
			return
		}
		rc, err := svc.DownloadFile(r.Context(), nodeID, chi.URLParam(r, "id"), path)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		defer rc.Close()
		name := strings.TrimPrefix(path, "/")
		name = strings.ReplaceAll(name, "/", "_")
		w.Header().Set("Content-Type", "application/x-tar")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"%s.tar\"", name))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, rc)
	}
}

// containerFileUploadHandler writes a file into the container filesystem at
// ?path= (destination directory). Two body shapes are accepted:
//   • application/x-tar（或其它非 multipart）：请求体本身即 tar 流（API 客户端）；
//   • multipart/form-data：字段 file 为单个文件，服务端在内存中封装成 tar
//     （浏览器前端不需要自己构造 tar）。
func containerFileUploadHandler(svc *container.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "nodeId"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		path := r.URL.Query().Get("path")
		if path == "" {
			writeErr(w, 400, 4000, "path query required")
			return
		}
		var content io.Reader = r.Body
		if strings.HasPrefix(r.Header.Get("Content-Type"), "multipart/") {
			if err := r.ParseMultipartForm(64 << 20); err != nil {
				writeErr(w, 400, 4000, "invalid multipart form")
				return
			}
			file, header, err := r.FormFile("file")
			if err != nil {
				writeErr(w, 400, 4000, "file field required")
				return
			}
			defer file.Close()
			tarBuf := &bytes.Buffer{}
			tw := tar.NewWriter(tarBuf)
			if err := writeTarFile(tw, header.Filename, file, header.Size); err != nil {
				writeErr(w, 500, 5000, "package tar failed")
				return
			}
			if err := tw.Close(); err != nil {
				writeErr(w, 500, 5000, "package tar failed")
				return
			}
			content = bytes.NewReader(tarBuf.Bytes())
		}
		if err := svc.UploadFile(r.Context(), nodeID, chi.URLParam(r, "id"), path, content); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "uploaded"})
	}
}

// writeTarFile writes one file entry into a tar stream (uploads from the
// browser arrive as a single multipart file).
func writeTarFile(tw *tar.Writer, name string, r io.Reader, size int64) error {
	name = filepath.Base(name) // 防路径穿越：只允许文件名
	if name == "." || name == "/" || name == "" {
		return fmt.Errorf("invalid file name")
	}
	hdr := &tar.Header{Name: name, Mode: 0o644, Size: size}
	if err := tw.WriteHeader(hdr); err != nil {
		return err
	}
	_, err := io.Copy(tw, r)
	return err
}

// ─── drafts handlers ───

func draftSaveHandler(store container.DraftStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body container.DraftPayload
		if !decodeJSON(w, r, &body) {
			return
		}
		if body.Step < 1 || body.Step > 4 {
			writeErr(w, 400, 4000, "step must be 1..4")
			return
		}
		uid := userIDFrom(r)
		raw, _ := json.Marshal(body)
		d, err := store.Save(r.Context(), uid, body.Name, body.Step, raw)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, d)
	}
}

func draftListHandler(store container.DraftStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		drafts, err := store.GetByUser(r.Context(), userIDFrom(r))
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeItems(w, 200, drafts)
	}
}

func draftDeleteHandler(store container.DraftStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid id")
			return
		}
		if err := store.Delete(r.Context(), id, userIDFrom(r)); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "deleted"})
	}
}

// ─── image handlers ───

func imageListHandler(svc *image.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := svc.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, rows)
	}
}

// imagePullTimeout bounds background image pulls started by the handler.
const imagePullTimeout = 10 * time.Minute

// imageProgressBroadcaster decouples the pull handler from the concrete WS
// hub (tests use a recorder; production injects *ws.Hub).
type imageProgressBroadcaster interface {
	BroadcastImage(ref string, data any)
}

func imagePullHandler(svc *image.Service, wsHub imageProgressBroadcaster) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			NodeID     int64  `json:"node_id"`
			Ref        string `json:"ref"`
			RegistryID int64  `json:"registry_id"` // 9.4: use stored credential for this registry
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Ref == "" {
			writeErr(w, 400, 4000, "ref required")
			return
		}
		// Progress streamed over WS ch:"images" (pull events); respond 202 once
		// started. The goroutine owns the cancel: deferring it in the handler
		// cancelled every pull as soon as 202 was written (C4). A 10-minute
		// timeout bounds runaway pulls; failures are broadcast as error frames.
		pullCtx, pullCancel := context.WithTimeout(context.Background(), imagePullTimeout)
		// H17: the background pull must keep the caller's env scope.
		pullCtx = rbac.WithEnvScope(pullCtx, rbac.EnvScope(r.Context()))
		go func() {
			defer pullCancel()
			err := svc.PullWithRegistry(pullCtx, body.NodeID, body.Ref, body.RegistryID, func(f image.PullResult) {
				if wsHub != nil {
					wsHub.BroadcastImage(body.Ref, f)
				}
			})
			if err != nil {
				log.Printf("image pull %q on node %d failed: %v", body.Ref, body.NodeID, err)
				if wsHub != nil {
					wsHub.BroadcastImage(body.Ref, image.PullResult{
						Stage:   "Error",
						Message: err.Error(),
					})
				}
			}
		}()
		writeJSON(w, 202, map[string]string{"status": "pulling"})
	}
}

func imageLoadHandler(svc *image.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(64 << 20); err != nil {
			writeErr(w, 400, 4000, "multipart expected")
			return
		}
		defer r.MultipartForm.RemoveAll() // T1.2: clean uploaded temp files
		file, _, err := r.FormFile("file")
		if err != nil {
			writeErr(w, 400, 4000, "file field required")
			return
		}
		defer file.Close()
		nodeID, _ := strconv.ParseInt(r.FormValue("node_id"), 10, 64)
		tag := r.FormValue("tag")
		res, err := svc.Load(r.Context(), nodeID, file, tag)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 201, res)
	}
}

func imageRemoveHandler(svc *image.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		ref := imageRefFrom(r)
		if ref == "" {
			writeErr(w, 400, 4000, "image ref required")
			return
		}
		if err := svc.Remove(r.Context(), body.NodeID, ref); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "removed"})
	}
}

// imageRefFrom 取镜像引用：优先 query（M20：ref 可含 "/"），
// 回退到路径参数（旧客户端 DELETE /images/{ref}）。
func imageRefFrom(r *http.Request) string {
	if ref := r.URL.Query().Get("ref"); ref != "" {
		return ref
	}
	return chi.URLParam(r, "ref")
}

// ─── volume handlers ───

func volumeListHandler(svc *volume.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := svc.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, rows)
	}
}

func volumeCreateHandler(svc *volume.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var opts volume.CreateOpts
		if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
			writeErr(w, 400, 4000, "invalid body")
			return
		}
		if err := svc.Create(r.Context(), opts); err != nil {
			writeErr(w, 422, 4221, err.Error())
			return
		}
		writeJSON(w, 201, map[string]string{"status": "created"})
	}
}

// volumeExportHandler streams the volume's data as a tar download. The temp
// mount container on the node lives until the stream is fully sent (defer Close).
func volumeExportHandler(svc *volume.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID, _ := strconv.ParseInt(r.URL.Query().Get("node_id"), 10, 64)
		if nodeID == 0 {
			writeErr(w, 400, 4000, "node_id required")
			return
		}
		name := chi.URLParam(r, "name")
		rc, err := svc.Export(r.Context(), nodeID, name)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		defer rc.Close()
		// 卷名字符集受 Docker 限制（字母/数字/._-），直接进文件名安全。
		w.Header().Set("Content-Type", "application/x-tar")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=\"volume-%s.tar\"", name))
		w.WriteHeader(http.StatusOK)
		_, _ = io.Copy(w, rc)
	}
}

func volumeDetailHandler(svc *volume.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		d, err := svc.Detail(r.Context(), body.NodeID, chi.URLParam(r, "name"))
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, d)
	}
}

func volumeDeleteHandler(svc *volume.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := svc.Delete(r.Context(), body.NodeID, chi.URLParam(r, "name")); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "deleted"})
	}
}

// ─── network handlers ───

func networkListHandler(svc *nw.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		rows, err := svc.List(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, rows)
	}
}

func networkCreateHandler(svc *nw.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var opts nw.CreateOpts
		if err := json.NewDecoder(r.Body).Decode(&opts); err != nil {
			writeErr(w, 400, 4000, "invalid body")
			return
		}
		if err := svc.Create(r.Context(), opts); err != nil {
			writeErr(w, 422, 4222, err.Error())
			return
		}
		writeJSON(w, 201, map[string]string{"status": "created"})
	}
}

func networkDetailHandler(svc *nw.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		d, err := svc.Detail(r.Context(), body.NodeID, chi.URLParam(r, "name"))
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, d)
	}
}

func networkDeleteHandler(svc *nw.Service, confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !requireConfirm(w, r, confirm) {
			return
		}
		var body struct {
			NodeID int64 `json:"node_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if err := svc.Delete(r.Context(), body.NodeID, chi.URLParam(r, "name")); err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]string{"status": "deleted"})
	}
}

// ─── auth handlers ───

type loginRequest struct {
	Email    string `json:"email"`
	Password string `json:"password"` // legacy plaintext (API clients/tests)
	// EncryptedPassword is the RSA-OAEP(base64) ciphertext produced by the
	// browser with GET /auth/pubkey — passwords never travel in clear text.
	EncryptedPassword string `json:"encrypted_password"`
}

type verify2FARequest struct {
	ChallengeID string `json:"challenge_id"`
	Code        string `json:"code"`
}

func clientIP(r *http.Request) string {
	return realClientIP(r, trustedProxies)
}

// loginRateLimit throttles login/2FA-verify per (IP + account). Exceeding
// the window returns 429 + Retry-After before any credential check runs,
// so brute-force/credential-stuffing traffic is cut off at the edge.
// The body is peeked (and restored) so the downstream handler still sees it.
func loginRateLimit(limiter *auth.RateLimiter) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if limiter == nil {
				next.ServeHTTP(w, r)
				return
			}
			ip := clientIP(r)
			var body struct {
				Email string `json:"email"`
			}
			if r.Body != nil {
				raw, _ := io.ReadAll(r.Body)
				r.Body.Close()
				_ = json.Unmarshal(raw, &body)
				r.Body = io.NopCloser(bytes.NewReader(raw)) // rewind for the handler
			}
			// Per-account limiter throttles targeted attacks; a coarse
			// per-IP limiter caps sprayed attempts across many accounts.
			if !limiter.Allow("acct:"+ip+":"+body.Email) ||
				!limiter.Allow("ip:"+ip) {
				retry := int(limiter.Period() / time.Second)
				if retry < 1 {
					retry = 1
				}
				w.Header().Set("Retry-After", strconv.Itoa(retry))
				writeErr(w, 429, 4029, "too many login attempts, please try again later")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// pubkeyHandler serves the RSA public key the browser encrypts passwords
// with before POST /auth/login (never transmit plaintext passwords).
func pubkeyHandler(lc *auth.LoginCrypto) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if lc == nil {
			writeErr(w, 503, 5000, "password transport encryption unavailable")
			return
		}
		writeJSON(w, 200, map[string]string{"public_key": lc.PublicKeyPEM()})
	}
}

// resolvePassword decrypts the browser-encrypted password when present;
// falls back to the plaintext field for non-browser API clients.
func resolvePassword(lc *auth.LoginCrypto, req *loginRequest) (string, error) {
	if strings.TrimSpace(req.EncryptedPassword) != "" {
		if lc == nil {
			return "", errors.New("encrypted password submitted but server crypto unavailable")
		}
		return lc.DecryptPassword(req.EncryptedPassword)
	}
	return req.Password, nil
}

func loginHandler(login *auth.LoginService, lc *auth.LoginCrypto, auditMW *audit.AuditMiddleware) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req loginRequest
		if !decodeJSON(w, r, &req) {
			return // decodeJSON already wrote the error response (413/4000)
		}
		if strings.TrimSpace(req.Email) == "" {
			writeErr(w, 400, 4000, "email is required")
			return
		}
		password, err := resolvePassword(lc, &req)
		if err != nil {
			writeErr(w, 400, 4005, err.Error())
			return
		}
		result, err := login.Login(r.Context(), req.Email, password, clientIP(r))
		if err != nil {
			// 登录失败（凭据错误/账号停用）必须审计留痕。
			auditMW.Middleware("登录", "用户登录 %s", req.Email)(
				http.HandlerFunc(func(rw http.ResponseWriter, rr *http.Request) {
					st, code := errToStatus(err)
					writeErr(rw, st, code, err.Error())
				})).ServeHTTP(w, r)
			return
		}
		// 登录成功后将身份写入 context，审计中间件才能记录 user_id/actor_name。
		if result.UserID > 0 {
			r = r.WithContext(audit.SetActor(r.Context(), result.UserID, result.Username))
		}
		auditMW.Middleware("登录", "用户登录 %s", req.Email)(
			http.HandlerFunc(func(rw http.ResponseWriter, rr *http.Request) {
				writeJSON(rw, 200, result)
			})).ServeHTTP(w, r)
	}
}

// refreshHandler rotates the token pair: the presented refresh token must
// be valid and unused (single-use rotation); the old token is revoked and
// a fresh access/refresh pair is issued (phase 4.3).
func refreshHandler(jwt *auth.JWTManager, sessions *auth.SessionStore, login *auth.LoginService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			RefreshToken string `json:"refresh_token"`
		}
		if !decodeJSON(w, r, &body) || body.RefreshToken == "" {
			writeErr(w, 400, 4000, "refresh_token required")
			return
		}
		if !sessions.IsRefreshValid(body.RefreshToken) {
			writeErr(w, 401, 4001, "refresh token invalid or already used")
			return
		}
		claims, err := jwt.Verify(body.RefreshToken)
		if err != nil || claims.Type != auth.TokenTypeRefresh {
			writeErr(w, 401, 4001, "refresh token invalid")
			return
		}
		// single-use: revoke the presented token before issuing the new pair
		sessions.RevokeRefresh(body.RefreshToken)

		user, err := login.UserByID(r.Context(), claims.UserID)
		if err != nil || user == nil || !user.Enabled {
			writeErr(w, 401, 4002, "user no longer exists or is disabled")
			return
		}
		access, err := jwt.IssueAccessTokenWithCode(user.ID, user.Name, user.Role, user.RoleCode)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		refresh, err := jwt.IssueRefreshTokenWithCode(user.ID, user.Name, user.Role, user.RoleCode)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		// 登记新令牌：RefreshStore 是下次轮换的准入表，漏登记会让第二轮换
		// （登录约 30 分钟后）401 并把用户踢回登录页。
		sessions.SaveRefresh(refresh, user.ID)
		writeJSON(w, 200, map[string]string{
			"access_token":  access,
			"refresh_token": refresh,
		})
	}
}

// meHandler returns the authenticated identity and its effective permission
// set (H16: no client-side hard-coded role→perm map is authoritative).
func meHandler(matrix *rbac.RolePermMatrix) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, ok := r.Context().Value(auth.UserContextKey).(*auth.Claims)
		if !ok || claims == nil {
			writeErr(w, 401, 4001, "authentication required")
			return
		}
		// T2.4 Part B: prefer the stable role code for perm lookup.
		var perms []string
		if claims.RoleCode != "" {
			perms = matrix.GetPermsByCode(claims.RoleCode)
		}
		if perms == nil {
			perms = matrix.GetPerms(claims.Role)
		}
		if perms == nil {
			perms = []string{}
		}
		writeJSON(w, 200, map[string]any{
			"user_id":   claims.UserID,
			"username":  claims.Username,
			"role":      claims.Role,
			"role_code": claims.RoleCode,
			"perms":     perms,
		})
	}
}

func verify2FAHandler(login *auth.LoginService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var req verify2FARequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeErr(w, 400, 4000, "invalid request body")
			return
		}
		result, err := login.VerifyChallenge(r.Context(), req.ChallengeID, req.Code)
		if err != nil {
			st, code := errToStatus(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, result)
	}
}

func logoutHandler(sessions *auth.SessionStore, jwt *auth.JWTManager) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// Logout route is public (browser may drop the header); the token
		// still has to be read from the Authorization header to revoke it.
		accessToken := ""
		if h := r.Header.Get("Authorization"); len(h) > 7 && h[:7] == "Bearer " {
			accessToken = h[7:]
		}
		var body struct {
			RefreshToken string `json:"refresh_token"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)

		if accessToken != "" {
			sessions.Logout(accessToken, body.RefreshToken, jwt)
		} else if body.RefreshToken != "" {
			sessions.RevokeRefresh(body.RefreshToken)
		}
		writeJSON(w, 200, map[string]interface{}{"status": "logged out"})
	}
}

// confirmHandler issues a one-time confirmation token for sensitive ops
// (node/container deletion) — P0-6: real server-side issuance, never constant.
func confirmHandler(confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		uid := userIDFrom(r)
		if uid == 0 {
			writeErr(w, 401, 4001, "authentication required")
			return
		}
		tok, err := confirm.Issue(uid)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"confirm_token": tok})
	}
}

// confirmVerifyHandler validates a confirmation token (one-time use).
func confirmVerifyHandler(confirm *auth.ConfirmService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Token string `json:"token"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Token == "" {
			writeErr(w, 400, 4000, "token required")
			return
		}
		uid := userIDFrom(r)
		valid := uid != 0 && confirm.Verify(body.Token, uid)
		writeJSON(w, 200, map[string]bool{"valid": valid})
	}
}

// ─── global search handler (P1遗留补齐) ─────────────────────

func searchHandler(matrix *rbac.RolePermMatrix, nodeSvc *node.Service, containerSvc *container.Service, imageSvc *image.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		claims, _ := r.Context().Value(auth.UserContextKey).(*auth.Claims)

		// T3.1: per-group permission gating. A group is only returned when
		// the caller has the corresponding view perm. pages are navigation
		// hints and need no perm.
		hasPerm := func(perm string) bool {
			if claims == nil {
				return false
			}
			if claims.RoleCode != "" && matrix.HasByCode(claims.RoleCode, perm) {
				return true
			}
			return matrix.Has(claims.Role, perm)
		}
		hasNodes := hasPerm("nodes:view")
		hasContainers := hasPerm("containers:view")
		hasImages := hasPerm("images:view")

		// Three resource perms all absent → 403/4003.
		if !hasNodes && !hasContainers && !hasImages {
			writeJSON(w, 403, map[string]interface{}{"code": 4003, "error": "forbidden"})
			return
		}

		kw := r.URL.Query().Get("kw")
		if kw == "" {
			writeJSON(w, 200, map[string]interface{}{
				"pages":      []interface{}{},
				"containers": []interface{}{},
				"nodes":      []interface{}{},
				"images":     []interface{}{},
			})
			return
		}
		lk := strings.ToLower(kw)

		// pages: match page names (navigation, no perm gate)
		pageNames := []string{
			"概览仪表盘", "节点管理", "容器管理", "镜像管理",
			"数据卷管理", "网络管理", "监控中心", "操作审计", "系统设置",
		}
		var pages []map[string]string
		for _, p := range pageNames {
			if strings.Contains(strings.ToLower(p), lk) {
				pages = append(pages, map[string]string{"name": p})
			}
		}

		// containers
		containers := []map[string]string{}
		containersErr := false
		if hasContainers {
			res, err := containerSvc.List(r.Context(), container.ListFilter{Kw: kw})
			if err != nil {
				containersErr = true
			} else {
				for _, c := range res.Items {
					containers = append(containers, map[string]string{
						"name": c.Name, "node": c.Node, "image": c.Image, "status": c.Status,
					})
				}
			}
		}

		// nodes
		nodes := []map[string]string{}
		nodesErr := false
		if hasNodes {
			nodeList, err := nodeSvc.List(r.Context(), "", kw)
			if err != nil {
				nodesErr = true
			} else {
				for _, n := range nodeList {
					nodes = append(nodes, map[string]string{
						"name": n.Name, "host": n.Host, "env": n.Env, "status": n.Status,
					})
				}
			}
		}

		// images
		images := []map[string]string{}
		imagesErr := false
		if hasImages {
			imgList, err := imageSvc.List(r.Context())
			if err != nil {
				imagesErr = true
			} else {
				for _, img := range imgList {
					ref := img.Ref
					if ref == "" {
						ref = img.Repo + ":" + img.Tag
					}
					if strings.Contains(strings.ToLower(ref), lk) {
						images = append(images, map[string]string{
							"ref": ref, "node": img.Node,
						})
					}
				}
			}
		}

		// T3.2: if every permitted group failed, return 502/5001.
		permittedCount := 0
		failedCount := 0
		if hasContainers {
			permittedCount++
			if containersErr {
				failedCount++
			}
		}
		if hasNodes {
			permittedCount++
			if nodesErr {
				failedCount++
			}
		}
		if hasImages {
			permittedCount++
			if imagesErr {
				failedCount++
			}
		}
		if permittedCount > 0 && failedCount == permittedCount {
			writeJSON(w, 502, map[string]interface{}{"code": 5001, "error": "all search backends unavailable"})
			return
		}

		resp := map[string]interface{}{
			"pages": pages,
		}
		if hasContainers && !containersErr {
			resp["containers"] = containers
		}
		if hasNodes && !nodesErr {
			resp["nodes"] = nodes
		}
		if hasImages && !imagesErr {
			resp["images"] = images
		}
		writeJSON(w, 200, resp)
	}
}

// ─── monitor handlers (P3 §3.2) ─────────────────────────────

func monitorHandler(svc *monitor.Service, nodeSvc *node.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeIDStr := r.URL.Query().Get("node")
		rangeStr := r.URL.Query().Get("range")
		if rangeStr == "" {
			rangeStr = "1h"
		}
		var nodeID int64
		if nodeIDStr != "" {
			nodeID, _ = strconv.ParseInt(nodeIDStr, 10, 64)
		}
		// 仪表盘不带 node：聚合调用者可见节点（env 范围在节点列表处过滤），
		// 否则「全局资源负载」永远返回 has_data=false。
		if nodeID == 0 && nodeSvc != nil {
			nodes, err := nodeSvc.List(r.Context(), "", "")
			if err != nil {
				writeDomainErr(w, err)
				return
			}
			scope := rbac.EnvScope(r.Context())
			ids := make([]int64, 0, len(nodes))
			for _, n := range nodes {
				if rbac.EnvAllowed(scope, n.Env) {
					ids = append(ids, n.ID)
				}
			}
			writeJSON(w, 200, svc.GetMetricsAll(r.Context(), ids, rangeStr))
			return
		}
		res, err := svc.GetMetrics(r.Context(), nodeID, rangeStr)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, res)
	}
}

// monitorTopHandler returns the top-N containers by sort key (phase 4.2:
// MonitorView TOP8 previously read a mock shim; this is the real route).
func monitorTopHandler(svc *monitor.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID, _ := strconv.ParseInt(r.URL.Query().Get("node"), 10, 64)
		sortKey := r.URL.Query().Get("sort")
		if sortKey == "" {
			sortKey = "cpu"
		}
		top := svc.TopContainers(r.Context(), nodeID, sortKey, 8)
		writeJSON(w, 200, map[string]any{"items": top})
	}
}

func monitorExportHandler(svc *monitor.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		filename := fmt.Sprintf("dockops-monitor-%s.csv", nowStamp())
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		if err := svc.ExportSnapshot(r.Context(), w); err != nil {
			writeDomainErr(w, err)
			return
		}
	}
}

// ─── notification handlers (P3 §3.3) ────────────────────────

func notifyListHandler(svc *notify.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		unreadOnly := r.URL.Query().Get("unread") == "1"
		limit := 50
		if l, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && l > 0 {
			limit = l
		}
		items, err := svc.List(r.Context(), unreadOnly, limit)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		if items == nil {
			items = []*notify.Notification{}
		}
		writeJSON(w, 200, map[string]interface{}{"items": items})
	}
}

func notifyMarkReadHandler(svc *notify.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			ID int64 `json:"id"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ID == 0 {
			writeErr(w, 400, 4000, "id required")
			return
		}
		if err := svc.MarkRead(r.Context(), body.ID); err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	}
}

func notifyMarkAllReadHandler(svc *notify.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := svc.MarkAllRead(r.Context()); err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]string{"status": "ok"})
	}
}

func notifyUnreadCountHandler(svc *notify.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		count, err := svc.CountUnread(r.Context())
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]int{"count": count})
	}
}

// ─── agent ingestion (P3 §3.1) ──────────────────────────────

// agentTokenAuth validates the Bearer token against the stored per-node
// agent token (P0-7: DB lookup + constant-time compare; node id from route).
// lookup may be nil (tests) — then every request is rejected.
func agentTokenAuth(lookup func(ctx context.Context, nodeID int64) (string, error)) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
			if err != nil {
				writeErr(w, 400, 4000, "invalid node id")
				return
			}
			header := r.Header.Get("Authorization")
			if len(header) < 8 || header[:7] != "Bearer " {
				writeErr(w, 401, 4001, "agent token required")
				return
			}
			token := header[7:]
			if lookup == nil {
				writeErr(w, 401, 4001, "agent token authentication unavailable")
				return
			}
			stored, err := lookup(r.Context(), nodeID)
			if err != nil || stored == "" {
				writeErr(w, 401, 4001, "unknown node")
				return
			}
			if subtle.ConstantTimeCompare([]byte(token), []byte(stored)) != 1 {
				writeErr(w, 401, 4001, "invalid agent token")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

func agentMetricsHandler(svc *monitor.Service, notifySvc *notify.Service, wsHub *ws.Hub,
	heartbeat func(ctx context.Context, nodeID int64) error,
	nodeName func(ctx context.Context, nodeID int64) (string, error),
	hostReport func(ctx context.Context, nodeID int64, ips []string) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		nodeID, err := strconv.ParseInt(chi.URLParam(r, "id"), 10, 64)
		if err != nil {
			writeErr(w, 400, 4000, "invalid node id")
			return
		}
		// P0-8: parse the full snapshot, reject malformed frames early
		// instead of silently ingesting partial data.
		var snap agent.MetricsSnapshot
		if !decodeJSON(w, r, &snap) {
			return
		}
		if err := snap.Validate(); err != nil {
			writeErr(w, 422, 4224, err.Error())
			return
		}
		if err := svc.IngestAgent(r.Context(), nodeID, &snap); err != nil {
			writeDomainErr(w, err)
			return
		}
		// H1: a successful report is a liveness signal; mark the node online.
		// A heartbeat failure must not fail ingestion (metrics already buffered).
		if heartbeat != nil {
			if err := heartbeat(r.Context(), nodeID); err != nil {
				log.Printf("agent heartbeat node %d: %v", nodeID, err)
			}
		}
		// 主机网卡地址（节点管理「主机 IP」列）。新 Agent 在快照里用
		// host_ips 上报全部 IPv4；旧 Agent 没有该字段时退回连接来源 IP，
		// 至少显示一个地址。展示元数据，失败不影响指标入库。
		if hostReport != nil {
			ips := snap.HostIPs
			if ips == nil {
				if ip := clientIP(r); ip != "" {
					ips = []string{ip}
				}
			}
			if len(ips) > 0 {
				if err := hostReport(r.Context(), nodeID, ips); err != nil {
					log.Printf("agent host ip report node %d: %v", nodeID, err)
				}
			}
		}

		// evaluate alert rules
		diskPct := 0.0
		if snap.DiskTotal > 0 {
			diskPct = float64(snap.DiskUsed) / float64(snap.DiskTotal) * 100
		}
		if notifySvc != nil {
			// M12: 告警必须归属到具体节点。取不到名字时用 "节点#<id>" 兜底，
			// 避免去重键退化成 "disk_watermark:" 让多节点只告警一次。
			nodeLabel := fmt.Sprintf("节点#%d", nodeID)
			if nodeName != nil {
				if name, err := nodeName(r.Context(), nodeID); err == nil && name != "" {
					nodeLabel = name
				} else if err != nil {
					log.Printf("agent metrics node name %d: %v", nodeID, err)
				}
			}
			// 阶段十七 P0-2：规则改为从设置页维护（DB），命中后按
			// duration/silence 语义触发并分发到外部渠道。
			memPct := 0.0
			if snap.MemTotal > 0 {
				memPct = float64(snap.MemUsed) / float64(snap.MemTotal) * 100
			}
			in := notify.RuleInput{DiskPct: diskPct, CPUPct: snap.CPU, MemPct: memPct}
			for _, rule := range notifySvc.ActiveRules(r.Context()) {
				if rule.Type == "node_offline" {
					continue // 离线规则由离线扫描循环评估
				}
				notifySvc.EvaluateAndFire(r.Context(), rule, &nodeID, nodeLabel, in)
			}
		}

		// broadcast to WS subscribers. id must match the subscription key
		// the client registered (openMetricsSession subscribes with the
		// node id as string — empty id never matches, P0-4).
		if wsHub != nil {
			wsHub.Broadcast(nodeID, "node", strconv.FormatInt(nodeID, 10), map[string]any{
				"cpu": snap.CPU, "mem_used": snap.MemUsed, "mem_total": snap.MemTotal,
				"disk_used": snap.DiskUsed, "disk_total": snap.DiskTotal,
				"net_rx": snap.NetRX, "net_tx": snap.NetTX,
				"t": snap.Timestamp,
			})
		}

		writeJSON(w, 200, map[string]string{"status": "ok"})
	}
}

// agentCapabilitiesHandler negotiates the agent's capability set (P0-8):
// the agent announces its version in the body; the platform replies with
// the mode it will serve.
func agentCapabilitiesHandler(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Version string `json:"version"`
	}
	// body is optional on legacy agents
	_ = json.NewDecoder(r.Body).Decode(&body)

	mode := "metrics-only"
	writeJSON(w, 200, map[string]string{
		"mode":          mode,
		"agent_version": agent.AgentVersion,
	})
}

// ─── misc helpers ───

func userIDFrom(r *http.Request) int64 {
	claims, ok := r.Context().Value(auth.UserContextKey).(*auth.Claims)
	if !ok {
		return 0
	}
	return int64(claims.UserID)
}

// wsTicketHandler 为当前登录用户签发一次性 WS 握手票据（M27）。
// 角色使用稳定 code（与 wsAuthFunc 一致），ticket 默认 30s 失效。
func wsTicketHandler(store *auth.WSTicketStore) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if store == nil {
			writeErr(w, 501, 5001, "websocket ticket unavailable")
			return
		}
		claims, ok := r.Context().Value(auth.UserContextKey).(*auth.Claims)
		if !ok || claims == nil {
			writeErr(w, 401, 4001, "authentication required")
			return
		}
		role := claims.RoleCode
		if role == "" {
			role = claims.Role
		}
		ticket, err := store.Issue(int64(claims.UserID), role)
		if err != nil {
			writeErr(w, 500, 5000, "issue websocket ticket")
			return
		}
		writeJSON(w, 200, map[string]any{"ticket": ticket, "expires_in": 30})
	}
}

func nowStamp() string {
	return time.Now().UTC().Format("20060102-150405")
}

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}
