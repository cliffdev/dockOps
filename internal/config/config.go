package config

import (
	"encoding/hex"
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config holds all runtime configuration loaded from environment variables.
type Config struct {
	HTTPAddr        string
	DBDSN           string
	MasterKeyHex    string
	JWTAccessTTL    time.Duration
	JWTRefreshTTL   time.Duration
	ConfirmTTL      time.Duration
	TwoFATTL        time.Duration // pending 2FA challenge / enrollment lifetime
	RateLimitRPS    int
	RateLimitBurst  int
	LoginRateLimit  int           // login attempts per account+IP per window
	LoginRateWindow time.Duration // login rate-limit window
	ShutdownTimeout time.Duration
	BodyLimitJSON   int64  // max bytes for ordinary JSON request bodies
	BodyLimitLogin  int64  // max bytes for login / 2FA bodies
	BodyLimitUpload int64  // max bytes for multipart uploads (image load)
	TrustedProxies  string // comma-separated CIDR list of trusted proxy addresses
	// AgentImage is the agent container image referenced by the onboarding
	// command shown after node creation (节点以容器方式接入，无二进制下发)。
	AgentImage string
	// 阶段十七 P1-1：LDAP/AD 登录（URL 与 BaseDN 均非空才启用）。
	LDAPURL          string
	LDAPStartTLS     bool
	LDAPBindDN       string
	LDAPBindPassword string
	LDAPBaseDN       string
	LDAPUserFilter   string
	LDAPEmailAttr    string
	LDAPNameAttr     string
	LDAPDefaultRole  string
}

// Load reads configuration from environment variables with sensible defaults.
// DOCKOPS_MASTER_KEY is required — the app refuses to start without it.
func Load() (*Config, error) {
	cfg := &Config{
		HTTPAddr:         getEnv("DOCKOPS_HTTP_ADDR", ":8080"),
		DBDSN:            getEnv("DOCKOPS_DB_DSN", "postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable"),
		JWTAccessTTL:     parseDuration(getEnv("DOCKOPS_JWT_ACCESS_TTL", "15m"), 15*time.Minute),
		JWTRefreshTTL:    parseDuration(getEnv("DOCKOPS_JWT_REFRESH_TTL", "168h"), 7*24*time.Hour),
		ConfirmTTL:       parseDuration(getEnv("DOCKOPS_CONFIRM_TTL", "5m"), 5*time.Minute),
		TwoFATTL:         parseDuration(getEnv("DOCKOPS_2FA_TTL", "5m"), 5*time.Minute),
		RateLimitRPS:     getEnvInt("DOCKOPS_RATE_LIMIT_RPS", 100),
		RateLimitBurst:   getEnvInt("DOCKOPS_RATE_LIMIT_BURST", 200),
		LoginRateLimit:   getEnvInt("DOCKOPS_LOGIN_RATE_LIMIT", 5),
		LoginRateWindow:  parseDuration(getEnv("DOCKOPS_LOGIN_RATE_WINDOW", "1m"), time.Minute),
		ShutdownTimeout:  parseDuration(getEnv("DOCKOPS_SHUTDOWN_TIMEOUT", "30s"), 30*time.Second),
		BodyLimitJSON:    getEnvInt64("DOCKOPS_BODY_LIMIT_JSON", 1<<20),    // 1 MiB
		BodyLimitLogin:   getEnvInt64("DOCKOPS_BODY_LIMIT_LOGIN", 64<<10),  // 64 KiB
		BodyLimitUpload:  getEnvInt64("DOCKOPS_BODY_LIMIT_UPLOAD", 64<<20), // 64 MiB
		TrustedProxies:   os.Getenv("DOCKOPS_TRUSTED_PROXIES"),
		AgentImage:       getEnv("DOCKOPS_AGENT_IMAGE", "ghcr.io/dockops/dockops-agent:latest"),
		LDAPURL:          os.Getenv("DOCKOPS_LDAP_URL"),
		LDAPStartTLS:     os.Getenv("DOCKOPS_LDAP_STARTTLS") == "true" || os.Getenv("DOCKOPS_LDAP_STARTTLS") == "1",
		LDAPBindDN:       os.Getenv("DOCKOPS_LDAP_BIND_DN"),
		LDAPBindPassword: os.Getenv("DOCKOPS_LDAP_BIND_PASSWORD"),
		LDAPBaseDN:       os.Getenv("DOCKOPS_LDAP_BASE_DN"),
		LDAPUserFilter:   getEnv("DOCKOPS_LDAP_USER_FILTER", "(uid=%s)"),
		LDAPEmailAttr:    getEnv("DOCKOPS_LDAP_EMAIL_ATTR", "mail"),
		LDAPNameAttr:     getEnv("DOCKOPS_LDAP_NAME_ATTR", "cn"),
		LDAPDefaultRole:  getEnv("DOCKOPS_LDAP_DEFAULT_ROLE", "viewer"),
	}

	key := os.Getenv("DOCKOPS_MASTER_KEY")
	if key == "" {
		return nil, fmt.Errorf("DOCKOPS_MASTER_KEY environment variable is required (64 hex chars = 32-byte AES-256 key)")
	}
	if len(key) != 64 {
		return nil, fmt.Errorf("DOCKOPS_MASTER_KEY must be 64 hex characters (32 bytes), got %d", len(key))
	}
	if _, err := hex.DecodeString(key); err != nil {
		// 不回显 hex.DecodeString 错误细节（会包含密钥中的非法字符）
		return nil, fmt.Errorf("DOCKOPS_MASTER_KEY must be 64 hex characters (32 bytes), got invalid hex")
	}
	cfg.MasterKeyHex = key

	return cfg, nil
}

func getEnv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func getEnvInt(key string, fallback int) int {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.Atoi(v); err == nil {
			return n
		}
	}
	return fallback
}

func getEnvInt64(key string, fallback int64) int64 {
	if v := os.Getenv(key); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			return n
		}
	}
	return fallback
}

func parseDuration(s string, fallback time.Duration) time.Duration {
	if d, err := time.ParseDuration(s); err == nil {
		return d
	}
	return fallback
}
