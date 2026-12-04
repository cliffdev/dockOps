package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/pquerna/otp/totp"
	"golang.org/x/crypto/bcrypt"
)

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUserDisabled       = errors.New("user account is disabled")
	ErrInvalid2FA         = errors.New("invalid 2FA code")
	ErrChallengeExpired   = errors.New("invalid or expired challenge")
)

// UserRepository abstracts user lookups for the login service.
type UserRepository interface {
	GetByEmail(ctx context.Context, email string) (*UserRecord, error)
	GetByID(ctx context.Context, id int64) (*UserRecord, error)
}

// UserRecord is the user data needed for login.
type UserRecord struct {
	ID           int64
	Name         string
	Email        string
	Role         string // role name as registered in the RBAC matrix
	RoleCode     string // stable role code (T2.4 Part B: survives renames)
	PasswordHash string
	TOTPSecret   []byte // AES-256-GCM ciphertext; nil if 2FA not enabled
	Enabled      bool
}

// LoginResult is returned by Login.
type LoginResult struct {
	Need2FA      bool   `json:"need_2fa,omitempty"`
	ChallengeID  string `json:"challenge_id,omitempty"`
	UserID       int64  `json:"user_id,omitempty"`
	Username     string `json:"username,omitempty"`
	Role         string `json:"role,omitempty"`
	AccessToken  string `json:"access_token,omitempty"`
	RefreshToken string `json:"refresh_token,omitempty"`
}

// LoginChallenge holds a pending 2FA challenge.
type LoginChallenge struct {
	ChallengeID string
	UserID      int64
	Expiry      time.Time
}

// LoginService handles login with optional 2FA.
// Cipher (optional) decrypts AES-256-GCM sealed TOTP secrets from the DB;
// nil means secrets are plaintext (tests / unseeded installs).
type LoginService struct {
	repo         UserRepository
	jwt          *JWTManager
	refresh      *RefreshStore
	cipher       *crypto.Cipher
	challenges   map[string]*LoginChallenge
	challengeCap int
	challengeTTL time.Duration
	mu           sync.Mutex
	// 阶段十七 P1-1：LDAP/AD 登录（nil = 仅本地认证）。
	ldap            LDAPAuthenticator
	ldapProvisioner LDAPUserProvisioner
	ldapDefaultRole string
}

// defaultChallengeTTL is the pending-2FA lifetime when configuration does not
// override it.
const defaultChallengeTTL = 5 * time.Minute

// NewLoginService creates a login service.
func NewLoginService(repo UserRepository, jwt *JWTManager, refresh *RefreshStore) *LoginService {
	return &LoginService{
		repo:         repo,
		jwt:          jwt,
		refresh:      refresh,
		challenges:   make(map[string]*LoginChallenge),
		challengeCap: defaultTokenCapacity,
		challengeTTL: defaultChallengeTTL,
	}
}

// SetChallengeTTL overrides the pending-2FA lifetime (L9: configurable
// instead of the previous hard-coded five minutes).
func (s *LoginService) SetChallengeTTL(ttl time.Duration) {
	if ttl <= 0 {
		return
	}
	s.mu.Lock()
	s.challengeTTL = ttl
	s.mu.Unlock()
}

// SetChallengeCapacity bounds the pending-2FA challenge table (M5).
// SetLDAP wires directory authentication and first-login provisioning
// (阶段十七 P1-1). authn nil disables LDAP login.
func (s *LoginService) SetLDAP(authn LDAPAuthenticator, provisioner LDAPUserProvisioner, defaultRole string) {
	if defaultRole == "" {
		defaultRole = "viewer"
	}
	s.ldap = authn
	s.ldapProvisioner = provisioner
	s.ldapDefaultRole = defaultRole
}

func (s *LoginService) SetChallengeCapacity(n int) {
	if n <= 0 {
		n = defaultTokenCapacity
	}
	s.mu.Lock()
	s.challengeCap = n
	s.enforceChallengeCapacityLocked()
	s.mu.Unlock()
}

// SweepChallenges 清理已过期的 2FA 挑战（供后台清理循环调用）。
func (s *LoginService) SweepChallenges(now time.Time) {
	s.sweepChallenges(now)
}

func (s *LoginService) sweepChallenges(now time.Time) {
	s.mu.Lock()
	for id, c := range s.challenges {
		if now.After(c.Expiry) {
			delete(s.challenges, id)
		}
	}
	s.mu.Unlock()
}

func (s *LoginService) enforceChallengeCapacity() {
	s.mu.Lock()
	s.enforceChallengeCapacityLocked()
	s.mu.Unlock()
}

func (s *LoginService) enforceChallengeCapacityLocked() {
	for len(s.challenges) > s.challengeCap {
		var oldestID string
		var oldest time.Time
		for id, c := range s.challenges {
			if oldestID == "" || c.Expiry.Before(oldest) {
				oldestID, oldest = id, c.Expiry
			}
		}
		delete(s.challenges, oldestID)
	}
}

// NewLoginServiceWithCipher creates a login service that decrypts sealed
// TOTP secrets before validating 2FA codes (production wiring).
func NewLoginServiceWithCipher(repo UserRepository, jwt *JWTManager, refresh *RefreshStore, cipher *crypto.Cipher) *LoginService {
	s := NewLoginService(repo, jwt, refresh)
	s.cipher = cipher
	return s
}

// Login validates credentials. If the user has TOTP enabled, returns Need2FA=true.
func (s *LoginService) Login(ctx context.Context, email, password, clientIP string) (*LoginResult, error) {
	user, err := s.repo.GetByEmail(ctx, email)
	if err != nil {
		return nil, fmt.Errorf("lookup user: %w", err)
	}
	if user != nil && !user.Enabled {
		return nil, ErrUserDisabled
	}

	localOK := false
	if user != nil {
		localOK = bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(password)) == nil
	}

	// 阶段十七 P1-1：本地校验失败或用户不存在时尝试 LDAP；LDAP 成功即
	// 视为通过（首次登录自动建本地用户，默认只读角色）。本地密码永远优先，
	// 避免目录故障把本地 admin 锁在门外。
	if !localOK && s.ldap != nil {
		ident, lerr := s.ldap.Authenticate(ctx, email, password)
		if lerr != nil {
			if errors.Is(lerr, ErrInvalidCredentials) {
				return nil, ErrInvalidCredentials
			}
			return nil, lerr // 目录不可用：明确报错，不伪装成凭证错误
		}
		if user == nil {
			if s.ldapProvisioner == nil {
				return nil, ErrInvalidCredentials
			}
			user, err = s.ldapProvisioner.EnsureLDAPUser(ctx, ident.Email, ident.DisplayName, s.ldapDefaultRole)
			if err != nil {
				return nil, fmt.Errorf("provision ldap user: %w", err)
			}
			if user == nil {
				return nil, ErrInvalidCredentials
			}
		}
	} else if !localOK {
		return nil, ErrInvalidCredentials
	}

	return s.challengeOrTokens(user)
}

// challengeOrTokens issues a 2FA challenge when TOTP is enabled, otherwise
// returns access/refresh tokens.
func (s *LoginService) challengeOrTokens(user *UserRecord) (*LoginResult, error) {
	if len(user.TOTPSecret) > 0 {
		challengeID, err := generateChallengeID()
		if err != nil {
			return nil, fmt.Errorf("issue 2FA challenge: %w", err)
		}
		s.mu.Lock()
		s.challenges[challengeID] = &LoginChallenge{
			ChallengeID: challengeID,
			UserID:      user.ID,
			Expiry:      time.Now().Add(s.challengeTTL),
		}
		s.enforceChallengeCapacityLocked()
		s.mu.Unlock()
		return &LoginResult{
			Need2FA:     true,
			ChallengeID: challengeID,
		}, nil
	}
	return s.issueTokens(user)
}

// VerifyChallenge validates a TOTP code and returns tokens.
func (s *LoginService) VerifyChallenge(ctx context.Context, challengeID, code string) (*LoginResult, error) {
	s.mu.Lock()
	challenge, ok := s.challenges[challengeID]
	if !ok || time.Now().After(challenge.Expiry) {
		s.mu.Unlock()
		return nil, ErrChallengeExpired
	}
	delete(s.challenges, challengeID)
	s.mu.Unlock()

	user, err := s.repo.GetByID(ctx, challenge.UserID)
	if err != nil || user == nil {
		return nil, ErrInvalidCredentials
	}
	if !VerifyTOTP(user.TOTPSecret, code, s.cipher) {
		return nil, ErrInvalid2FA
	}

	return s.issueTokens(user)
}

// UserByID fetches a user record by id (refresh flow re-derives identity).
func (s *LoginService) UserByID(ctx context.Context, id int64) (*UserRecord, error) {
	if s.repo == nil {
		return nil, errors.New("user repository unavailable")
	}
	return s.repo.GetByID(ctx, id)
}

func (s *LoginService) issueTokens(user *UserRecord) (*LoginResult, error) {
	access, err := s.jwt.IssueAccessTokenWithCode(user.ID, user.Name, user.Role, user.RoleCode)
	if err != nil {
		return nil, fmt.Errorf("issue access: %w", err)
	}
	refresh, err := s.jwt.IssueRefreshTokenWithCode(user.ID, user.Name, user.Role, user.RoleCode)
	if err != nil {
		return nil, fmt.Errorf("issue refresh: %w", err)
	}
	if s.refresh != nil {
		s.refresh.Save(refresh, user.ID)
	}
	return &LoginResult{
		UserID:       user.ID,
		Username:     user.Name,
		Role:         user.Role,
		AccessToken:  access,
		RefreshToken: refresh,
	}, nil
}

// generateChallengeID returns a 128-bit random hex id. A rand failure is
// reported instead of silently producing an all-zero (guessable) id.
func generateChallengeID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generate challenge id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// bcryptGenerate is a helper for tests.
func bcryptGenerate(password []byte) ([]byte, error) {
	return bcrypt.GenerateFromPassword(password, bcrypt.DefaultCost)
}

// VerifyTOTP validates a TOTP code against a secret. When cipher is set, the
// secret is AES-256-GCM ciphertext and is decrypted first (production);
// with nil cipher the secret is used as-is (plaintext, tests).
func VerifyTOTP(secret []byte, code string, cipher *crypto.Cipher) bool {
	if len(secret) == 0 || code == "" {
		return false
	}
	plain := secret
	if cipher != nil {
		dec, err := cipher.Open(secret)
		if err != nil {
			return false // undecryptable secret cannot validate
		}
		plain = dec
	}
	return totp.Validate(code, string(plain))
}
