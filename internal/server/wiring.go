package server

import (
	"context"
	"errors"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/cliffdev/dockops/internal/ws"
)

// wsAuthFunc verifies the ?token= credential for the websocket endpoint.
// Only access tokens may open a WS session; refresh tokens are for
// /auth/refresh and must not be usable here (C6). 阶段十八：revoked access
// tokens are rejected here too (the HTTP middleware already checks).
func wsAuthFunc(jwtMgr *auth.JWTManager, sessions *auth.SessionStore) ws.AuthFunc {
	return func(token string) (int64, string, error) {
		claims, err := jwtMgr.Verify(token)
		if err != nil {
			return 0, "", err
		}
		if claims.Type != auth.TokenTypeAccess {
			return 0, "", auth.ErrAccessTokenRequired
		}
		if sessions != nil && sessions.IsRevoked(claims.ID) {
			return 0, "", errors.New("token revoked")
		}
		// T4.4: prefer the stable role code so WS checkers hit the
		// code-keyed matrix (envsByCode/permsByCode); fall back to the
		// display name for legacy tokens without rcode.
		role := claims.RoleCode
		if role == "" {
			role = claims.Role
		}
		return int64(claims.UserID), role, nil
	}
}

// buildAuthServices assembles the JWT manager, session store and login
// service. The session store and the login service share one RefreshStore:
// tokens issued at login must be the same tokens /auth/refresh and logout
// validate (C1 — two stores meant refresh always 401 and users were forced
// out every 15 minutes).
func buildAuthServices(repo auth.UserRepository, masterKey []byte, accessTTL, refreshTTL time.Duration, cipher *crypto.Cipher) (*auth.JWTManager, *auth.SessionStore, *auth.LoginService) {
	jwtMgr := auth.NewJWTManager(masterKey, accessTTL, refreshTTL)
	refreshStore := auth.NewRefreshStore(jwtMgr)
	sessions := auth.NewSessionStore(refreshStore)
	loginSvc := auth.NewLoginServiceWithCipher(repo, jwtMgr, refreshStore, cipher)
	return jwtMgr, sessions, loginSvc
}

// startTokenSweepLoop 定期清理三张内存令牌表中的过期记录（M5）。
// RefreshStore / 确认令牌 / 2FA 挑战都带 TTL，若不主动清理，长期运行的
// 进程会持续增长；容量上限只是兜底，清理才是常态。
func startTokenSweepLoop(ctx context.Context, interval time.Duration,
	sessions *auth.SessionStore, confirm *auth.ConfirmService, login *auth.LoginService,
	tickets *auth.WSTicketStore) {
	if interval <= 0 {
		interval = 5 * time.Minute
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			if sessions != nil {
				sessions.Sweep(now)
			}
			if confirm != nil {
				confirm.Sweep(now)
			}
			if login != nil {
				login.SweepChallenges(now)
			}
			if tickets != nil {
				tickets.Sweep(now)
			}
		}
	}
}
