package server

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"

	"strings"
	"syscall"
	"time"

	"github.com/cliffdev/dockops/internal/agentmux"
	"github.com/cliffdev/dockops/internal/api"
	"github.com/cliffdev/dockops/internal/audit"
	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/config"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/cliffdev/dockops/internal/db"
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
	"github.com/cliffdev/dockops/internal/ws"
	"github.com/jackc/pgx/v5"
)

// Server is the main HTTP server.
type Server struct {
	httpServer *http.Server
	cfg        *config.Config
}

// New creates a server from config.
func New(cfg *config.Config) (*Server, error) {
	ctx := context.Background()

	// Connect to DB
	pool, err := db.New(ctx, cfg.DBDSN)
	if err != nil {
		return nil, err
	}
	if err := pool.Migrate(ctx); err != nil {
		return nil, err
	}

	// Decode master key
	masterKey, err := decodeHexKey(cfg.MasterKeyHex)
	if err != nil {
		return nil, err
	}
	// T1.4: JWT signing key and AES cipher key are derived independently via
	// HKDF-SHA256 so that compromising one does not compromise the other.
	// The master key itself is never used directly as either key.
	jwtKey, cipherKey, err := auth.DeriveKeyPair(masterKey)
	if err != nil {
		return nil, fmt.Errorf("key derivation: %w", err)
	}
	// Cipher is shared by node credentials (ssh_secret), registry tokens
	// and TOTP secrets — one AES-256-GCM instance for the whole process.
	cipher, err := crypto.New(cipherKey)
	if err != nil {
		return nil, err
	}

	// Services
	// Login: auth.UserRepository backed by pgx (v1: role derived from email —
	// the seeded admin account is 系统管理员, others 只读访客).
	// cipher decrypts sealed TOTP secrets (P0-3).
	userRepo := pgxUserRepo{pool: pool}
	// One shared RefreshStore across SessionStore and LoginService (C1).
	jwtMgr, sessions, loginSvc := buildAuthServices(userRepo, jwtKey,
		cfg.JWTAccessTTL, cfg.JWTRefreshTTL, cipher)
	// 阶段十七 P1-4：refresh 会话持久化——重启后把未过期未吊销的登记载回
	// 内存，避免平台升级/重启导致全员被登出；轮换与吊销双写 ops_sessions。
	sessions.SetRefreshPersister(&PgRefreshPersister{Pool: pool})
	// 阶段十八：access token 吊销名单同样落库（028）——重启/多实例后登出
	// 状态不丢失；HTTP 中间件与 WS 鉴权两条入口都查。
	sessions.SetAccessRevoker(&PgAccessRevoker{Pool: pool})
	if err := sessions.RestoreRefresh(ctx); err != nil {
		log.Printf("restore refresh sessions: %v", err)
	}
	confirm := auth.NewConfirmService(cfg.ConfirmTTL)
	// L9: the pending-2FA lifetime is configuration, not a hard-coded 5m.
	loginSvc.SetChallengeTTL(cfg.TwoFATTL)
	// 阶段十七 P1-1：LDAP/AD 登录（未配置 URL/BaseDN 时保持仅本地认证）。
	ldapCfg := auth.LDAPConfig{
		URL: cfg.LDAPURL, StartTLS: cfg.LDAPStartTLS,
		BindDN: cfg.LDAPBindDN, BindPassword: cfg.LDAPBindPassword,
		BaseDN: cfg.LDAPBaseDN, UserFilter: cfg.LDAPUserFilter,
		EmailAttr: cfg.LDAPEmailAttr, NameAttr: cfg.LDAPNameAttr,
		DefaultRole: cfg.LDAPDefaultRole,
	}
	if ldapCfg.Enabled() {
		loginSvc.SetLDAP(auth.NewLDAPClient(ldapCfg), &pgxLDAPProvisioner{Pool: pool, repo: userRepo}, ldapCfg.DefaultRole)
		log.Printf("ldap: enabled (url=%s base=%s)", ldapCfg.URL, ldapCfg.BaseDN)
	}
	// M27：/ws 优先兑换一次性 ticket，避免长期 access token 出现在 URL。
	tickets := auth.NewWSTicketStore(30 * time.Second)
	// M5：refresh / 确认令牌 / 2FA 挑战 / WS ticket 按 TTL 定期清理。
	go startTokenSweepLoop(ctx, 5*time.Minute, sessions, confirm, loginSvc, tickets)
	matrix := rbac.NewRolePermMatrix()
	matrix.SeedDefaultMatrix()

	// Login password transport encryption: RSA-2048 keypair (browser fetches
	// the public key, encrypts the password, never sends plaintext) plus a
	// per-(IP+account) rate limiter blunting credential stuffing.
	loginCrypto, err := auth.NewLoginCrypto()
	if err != nil {
		return nil, fmt.Errorf("login crypto: %w", err)
	}
	loginLimiter := auth.NewRateLimiter(cfg.LoginRateLimit, cfg.LoginRateWindow)

	// Domain wiring: node repo → docker shim → domain services.
	// 节点接入唯一通道：agent 出站 WS 隧道（无 SSH、无节点入站端口）。
	// Docker 操作由 AgentNodeClient 经隧道转发到节点本地 docker.sock。
	nodeRepo := &node.PgxNodeRepo{Pool: pool}
	nodeSvc := node.NewService(nodeRepo)
	tunnels := agentmux.NewPool()
	nodeSvc.SetTunnelStatus(tunnels)
	shim := dockershim.NewAgentNodeClient(nodeRepo, tunnels)
	// 连接测试/规格采集都走 agent 隧道。
	nodeSvc.SetEnginePinger(shim)
	nodeSvc.SetFactsCollector(shim)

	nodeIDs := func() []int64 {
		nodes, err := nodeRepo.List(ctx, "", "")
		if err != nil {
			return nil
		}
		ids := make([]int64, 0, len(nodes))
		for _, n := range nodes {
			ids = append(ids, n.ID)
		}
		return ids
	}

	draftStore := &container.PgxDraftStore{Pool: pool}
	containerSvc := container.NewService(shim, draftStore, nodeIDs)
	imageSvc := image.NewService(shim, nodeIDs)
	volumeSvc := volume.NewService(shim, nodeIDs)
	networkSvc := nw.NewService(shim, nodeIDs)

	// P3: monitor + notify services
	monitorSvc := monitor.NewService(960) // 4h @ 15s
	// 阶段十七 P0-1：宿主机指标 15s 批量落库（ops_metric_samples，019），
	// 超 4h 内存窗口的查询改读 PG；sink 只入内存缓冲不阻塞采集。
	metricSink := monitor.NewPgSink(pool, 0)
	monitorSvc.SetSink(metricSink)
	monitorSvc.SetHistory(&monitor.PgHistory{Pool: pool})
	go monitor.StartFlushSinkLoop(ctx, metricSink, 15*time.Second)
	// 阶段十八：容器级指标 15s 批量落库（ops_container_metric_samples，026），
	// 容器详情历史曲线读取同一张表；与宿主机 sink 同周期、独立缓冲。
	containerSink := monitor.NewPgContainerSink(pool, 0)
	monitorSvc.SetContainerSink(containerSink)
	monitorSvc.SetContainerHistory(&monitor.PgHistory{Pool: pool})
	go monitor.StartFlushContainerSinkLoop(ctx, containerSink, 15*time.Second)
	notifyRepo := &notify.SQLRepo{Pool: pool}
	notifySvc := notify.NewService(notifyRepo, &notify.PgAuditWriter{Pool: pool})
	// 阶段十七 P0-2：规则与渠道持久化 + 邮件/webhook 分发。
	notifySvc.SetRuleStore(notifyRepo)
	notifySvc.SetChannelStore(notifyRepo)
	notifySender := &notify.MultiSender{
		Webhook: &notify.WebhookSender{Cipher: cipher},
		Email:   &notify.EmailSender{Cipher: cipher},
	}
	notifySvc.SetChannelSender(notifySender)

	// Heartbeat: agent 隧道注册与 15s 指标上报都是存活信号（H1）；离线判定
	// 由 offline 扫描按 last_heartbeat_at 完成。SSH 隧道探活循环已随 SSH 移除。
	go startOfflineAlertLoop(ctx, nodeRepo, notifySvc)

	// 节点规格补采（docker/os/核数/内存），启动即跑一轮，避免等第一个 tick。
	go func() {
		refreshStaleFacts(ctx, nodeSvc, time.Now().Add(-factsRefreshStale), log.Printf)
		startNodeFactsLoop(ctx, nodeSvc, factsRefreshInterval, factsRefreshStale, log.Printf)
	}()

	// M25 / 9.4: audit partitions pre-created (current + 3 months) and fully
	// expired ones (>180d) dropped daily. App roles have no UPDATE/DELETE on
	// ops_audit_records, so partition drop is the only pruning path.
	retention := audit.NewRetentionService(&audit.PgPartitionStore{Pool: pool},
		180*24*time.Hour, 3)
	go audit.StartRetentionLoop(ctx, retention, 24*time.Hour, log.Printf)

	// P3: ContainerStats collection loop (15s, parallel per node)
	// 阶段十七 P1-5：同一循环顺带做容器退出侦测（running → exited 且退出码非 0）。
	exitWatcher := newContainerExitWatcher(notifySvc)
	go startContainerStatsLoop(ctx, shim, nodeRepo, monitorSvc, exitWatcher)

	// WS hub: auth via JWT, resolver over node service, exec + logs via shim
	resolver := ws.NewResolver(nodeSvc, shim)
	hub := ws.NewHub(wsAuthFunc(jwtMgr, sessions), resolver, ws.NewDockerExecFactory(shim), ws.NewLogsSource(shim).Source)
	hub.SetTicketAuth(func(cred string) (int64, string, error) {
		uid, role, ok := tickets.Redeem(cred)
		if !ok {
			return 0, "", errors.New("invalid websocket ticket")
		}
		return uid, role, nil
	})
	// Channel authorization: term/logs/metrics/images are RBAC-gated (C7).
	// T4.4: wsAuthFunc now returns the stable role code when available;
	// checkers try code first, then fall back to the display name for
	// legacy tokens without rcode.
	hub.SetPermChecker(func(role, perm string) bool {
		if matrix.HasByCode(role, perm) {
			return true
		}
		return matrix.Has(role, perm)
	})
	// H17: a dev-scoped role cannot open terminals/logs on prod nodes.
	hub.SetEnvChecker(func(role string, nodeID int64) bool {
		scope := matrix.RoleEnvByCode(role)
		if scope == "" {
			scope = matrix.RoleEnv(role)
		}
		return rbac.EnvAllowed(scope, shim.NodeEnv(context.Background(), nodeID))
	})
	// wire hub as the metrics broadcaster — hub.Broadcast pushes to WS subscribers
	hub.SetMetricsBroadcaster(hub)

	wsHandler := &ws.WSHandler{Hub: hub}

	auditMW := audit.NewAuditMiddleware(&audit.PgWriter{Pool: pool})

	// 计数快照（仪表盘「较昨日」）：容器/镜像/卷/网络的数量只在节点上，
	// 必须定期落库才有历史可比。15 分钟一次，保留 7 天。
	statsSvc := stats.NewService(&stats.PgRepo{Pool: pool},
		newCountsCollector(nodeSvc, containerSvc, imageSvc, volumeSvc, networkSvc))
	stats.StartLoop(ctx, statsSvc, stats.SnapshotInterval, log.Printf)

	// User/role/registry admin services (settings page wiring, phase 4.1).
	userSvc := user.NewService(&serverPgxUserRepo{Pool: pool})
	roleSvc := role.NewService(pool, matrix)
	// Load the persisted role→perms/env_scope matrix before serving: JWT and
	// WS authorisation resolve roles by stable code, which SeedDefaultMatrix
	// does not populate.
	if err := roleSvc.ReloadMatrix(ctx); err != nil {
		return nil, fmt.Errorf("load rbac matrix: %w", err)
	}
	registrySvc := registry.NewPgService(pool, cipher)
	// 9.4: registry credentials drive private-image pulls. Resolution by ref
	// host or explicit registry id; failures degrade to anonymous pulls.
	imageSvc.SetAuthResolver(registry.NewAuthResolver(registrySvc, cipher))
	// 9.4: self-service TOTP enrollment shares the user table and the process
	// cipher. Enrollment is two-phase; nothing is stored until a valid code
	// is supplied by the user.
	totpSvc := auth.NewTOTPService(userRepo, cipher)
	// L9: enrollment (不可见密钥的确认窗口) 与登录挑战使用同一配置。
	totpSvc.SetTTL(cfg.TwoFATTL)

	router := api.NewRouter(api.Deps{
		JWT:            jwtMgr,
		Login:          loginSvc,
		Session:        sessions,
		Confirm:        confirm,
		Matrix:         matrix,
		AuditMW:        auditMW,
		NodeService:    nodeSvc,
		ContainerSvc:   containerSvc,
		ImageSvc:       imageSvc,
		VolumeSvc:      volumeSvc,
		StatsSvc:       statsSvc,
		NetworkSvc:     networkSvc,
		DraftStore:     draftStore,
		WsHub:          hub,
		WsHandler:      wsHandler,
		MonitorSvc:     monitorSvc,
		NotifySvc:      notifySvc,
		Templates:      &container.PgTemplateStore{Pool: pool},
		AlertRules:     notifyRepo,
		NotifyChannels: notifyRepo,
		NotifySender:   notifySender,
		Cipher:         cipher,
		UserSvc:        userSvc,
		RoleSvc:        roleSvc,
		RegistrySvc:    registrySvc,
		AuditRepo:      &audit.PgRepo{Pool: pool},
		LoginCrypto:    loginCrypto,
		LoginLimiter:   loginLimiter,
		TOTP:           totpSvc,
		AgentTokenLookup: func(ctx context.Context, id int64) (string, error) {
			return nodeSvc.AgentToken(ctx, id)
		},
		// Agent tunnel: sessions pool + token reverse lookup (fail closed).
		AgentTunnels: tunnels,
		AgentTokensAll: func(ctx context.Context) (map[int64]string, error) {
			nodes, err := nodeRepo.List(ctx, "", "")
			if err != nil {
				return nil, err
			}
			m := make(map[int64]string, len(nodes))
			for _, n := range nodes {
				t, err := nodeRepo.AgentToken(ctx, n.ID)
				if err != nil {
					return nil, err
				}
				if t != "" {
					m[n.ID] = t
				}
			}
			return m, nil
		},
		AgentImage: cfg.AgentImage,
		// H1: every agent metrics report doubles as a heartbeat.
		NodeHeartbeat: nodeSvc.Heartbeat,
		// 多网卡主机地址随指标上报（节点管理「主机 IP」展示）。
		NodeHostReport: nodeSvc.ReportHostIPs,
		WSTicket:       tickets,
		NodeName: func(ctx context.Context, id int64) (string, error) {
			n, err := nodeSvc.Get(ctx, id)
			if err != nil || n == nil {
				return "", err
			}
			return n.Name, nil
		},
	})

	srv := &http.Server{
		Addr:         cfg.HTTPAddr,
		Handler:      router,
		ReadTimeout:  15 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
	}

	return &Server{httpServer: srv, cfg: cfg}, nil
}

// Run starts the server and blocks until signal.
func (s *Server) Run() error {
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGINT, syscall.SIGTERM)

	errCh := make(chan error, 1)
	go func() {
		log.Printf("DockOps listening on %s", s.cfg.HTTPAddr)
		if err := s.httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case sig := <-stop:
		log.Printf("received signal %v, shutting down...", sig)
	}

	ctx, cancel := context.WithTimeout(context.Background(), s.cfg.ShutdownTimeout)
	defer cancel()
	return s.httpServer.Shutdown(ctx)
}

// pgxUserRepo implements auth.UserRepository over pgxpool.
type pgxUserRepo struct{ pool *db.Pool }

func (r pgxUserRepo) GetByEmail(ctx context.Context, email string) (*auth.UserRecord, error) {
	return scanUser(r.pool.QueryRow(ctx,
		`SELECT u.id, u.name, u.email, u.password_hash, u.totp_secret, u.enabled, COALESCE(r.name,'只读访客'), COALESCE(r.code,'')
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id WHERE u.email=$1`, email))
}

func (r pgxUserRepo) GetByID(ctx context.Context, id int64) (*auth.UserRecord, error) {
	return scanUser(r.pool.QueryRow(ctx,
		`SELECT u.id, u.name, u.email, u.password_hash, u.totp_secret, u.enabled, COALESCE(r.name,'只读访客'), COALESCE(r.code,'')
		 FROM ops_users u LEFT JOIN ops_roles r ON r.id=u.role_id WHERE u.id=$1`, id))
}

// TOTPSecret / SetTOTPSecret implement auth.TOTPStore for self-service 2FA.
func (r pgxUserRepo) TOTPSecret(ctx context.Context, userID int64) ([]byte, error) {
	var secret []byte
	err := r.pool.QueryRow(ctx, `SELECT totp_secret FROM ops_users WHERE id=$1`, userID).Scan(&secret)
	return secret, err
}

func (r pgxUserRepo) SetTOTPSecret(ctx context.Context, userID int64, secret []byte) error {
	_, err := r.pool.Exec(ctx, `UPDATE ops_users SET totp_secret=$1 WHERE id=$2`, secret, userID)
	return err
}

func scanUser(row pgx.Row) (*auth.UserRecord, error) {
	var u auth.UserRecord
	err := row.Scan(&u.ID, &u.Name, &u.Email, &u.PasswordHash, &u.TOTPSecret, &u.Enabled, &u.Role, &u.RoleCode)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil // LoginService treats nil user as invalid credentials
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

func decodeHexKey(hexKey string) ([]byte, error) {
	key, err := hex.DecodeString(hexKey)
	if err != nil {
		// 不回显 hex.DecodeString 错误细节（会包含密钥中的非法字符）
		return nil, fmt.Errorf("invalid master key: not valid hexadecimal")
	}
	if len(key) != 32 {
		return nil, fmt.Errorf("invalid master key: must be 32 bytes hex, got %d bytes", len(key))
	}
	return key, nil
}

// statsSource 是容器统计循环所需的最小 Docker 能力集。
type statsSource interface {
	ContainerList(ctx context.Context, nodeID int64) ([]container.Row, error)
	ContainerStats(ctx context.Context, nodeID int64, id string) (map[string]any, error)
}

// nodeSource 是统计循环所需的节点列表能力。
type nodeSource interface {
	List(ctx context.Context, env, keyword string) ([]*node.Node, error)
}

// startContainerStatsLoop runs a 15s goroutine that polls ContainerStats
// for every container on every node (design §8 dual-channel: Agent=host,
// this loop=container). Failures on individual containers are skipped.
func startContainerStatsLoop(ctx context.Context, shim statsSource, repo nodeSource, svc *monitor.Service, watcher *containerExitWatcher) {
	runContainerStatsLoop(ctx, 15*time.Second, shim, repo, svc, watcher)
}

// runContainerStatsLoop is the cancellable form: it returns as soon as ctx is
// done so graceful shutdown does not leave a goroutine polling dead nodes.
func runContainerStatsLoop(ctx context.Context, interval time.Duration, shim statsSource, repo nodeSource, svc *monitor.Service, watcher *containerExitWatcher) {
	if interval <= 0 {
		interval = 15 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			collectContainerStats(ctx, shim, repo, svc, watcher, 10*time.Second)
		}
	}
}

// collectContainerStats 采集一轮所有节点的容器统计。
// M24：每个节点使用独立超时，单个节点卡死不会耗尽共享 ctx 让后续节点全部跳过。
func collectContainerStats(parent context.Context, shim statsSource, repo nodeSource, svc *monitor.Service, watcher *containerExitWatcher, perNode time.Duration) {
	if perNode <= 0 {
		perNode = 10 * time.Second
	}
	listCtx, cancel := context.WithTimeout(parent, perNode)
	nodes, err := repo.List(listCtx, "", "")
	cancel()
	if err != nil {
		return
	}
	for _, n := range nodes {
		collectNodeContainerStats(parent, shim, svc, watcher, n.ID, n.Name, perNode)
	}
}

func collectNodeContainerStats(parent context.Context, shim statsSource, svc *monitor.Service, watcher *containerExitWatcher, nodeID int64, nodeName string, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	containers, err := shim.ContainerList(ctx, nodeID)
	if err != nil {
		return
	}
	// 整轮替换：已删除/已停止的容器必须从 TOP 与列表指标中消失。
	snap := make([]monitor.ContainerStat, 0, len(containers))
	for _, c := range containers {
		if !strings.HasPrefix(c.Status, "Up") {
			continue // skip stopped containers
		}
		stats, err := shim.ContainerStats(ctx, nodeID, c.ID)
		if err != nil {
			continue
		}
		u := parseContainerUsage(stats)
		snap = append(snap, monitor.ContainerStat{
			NodeID: nodeID, Container: c.ID, Name: c.Name,
			CPU: u.CPU, MemUsage: u.MemUsage, MemLimit: u.MemLimit,
			NetRX: u.NetRX, NetTX: u.NetTX, Timestamp: time.Now().UnixMilli(),
		})
	}
	svc.ReplaceContainers(nodeID, snap)
	// 阶段十七 P1-5：异常退出侦测（只读对比，不额外请求节点）。
	watcher.observe(ctx, nodeID, nodeName, containers)
}
