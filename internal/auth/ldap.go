package auth

import (
	"context"
	"crypto/tls"
	"fmt"
	"strings"

	"github.com/go-ldap/ldap/v3"
)

// 阶段十七 P1-1：LDAP/AD 登录。
// 设计：LDAP 只作为登录凭证校验源；首次登录自动建本地用户（默认只读角色，
// 最小权限），后续登录仍走本地用户行（角色/2FA/启停状态由平台管理）。
// 本地账号密码校验失败或用户不存在时才尝试 LDAP，本地 admin 始终可兜底。

// LDAPConfig holds directory connection settings (环境变量注入).
type LDAPConfig struct {
	URL          string // ldap://host:389 或 ldaps://host:636
	StartTLS     bool   // ldap:// + StartTLS（通常 389 端口升级 TLS）
	BindDN       string // 服务账号，用于目录检索
	BindPassword string
	BaseDN       string
	UserFilter   string // 默认 (uid=%s)；AD 常用 (sAMAccountName=%s)
	EmailAttr    string // 默认 mail
	NameAttr     string // 默认 cn
	DefaultRole  string // 首登建号的默认角色代码，默认 viewer
}

// Enabled reports whether LDAP login is configured.
func (c LDAPConfig) Enabled() bool {
	return strings.TrimSpace(c.URL) != "" && strings.TrimSpace(c.BaseDN) != ""
}

// LDAPIdentity is the directory-verified identity.
type LDAPIdentity struct {
	Email       string
	DisplayName string
	DN          string
}

// LDAPAuthenticator verifies directory credentials (mockable in tests).
type LDAPAuthenticator interface {
	Authenticate(ctx context.Context, username, password string) (*LDAPIdentity, error)
}

// LDAPClient implements LDAPAuthenticator with go-ldap.
type LDAPClient struct {
	Config LDAPConfig
	// Dial is injectable for tests; nil → ldap.DialURL.
	Dial func(url string, opts ...ldap.DialOpt) (ldapConn, error)
}

// ldapConn is the subset of *ldap.Conn used here (mockable).
type ldapConn interface {
	Bind(username, password string) error
	Search(*ldap.SearchRequest) (*ldap.SearchResult, error)
	Close() error
	StartTLS(*tls.Config) error
}

// NewLDAPClient builds a client from config.
func NewLDAPClient(cfg LDAPConfig) *LDAPClient {
	if cfg.UserFilter == "" {
		cfg.UserFilter = "(uid=%s)"
	}
	if cfg.EmailAttr == "" {
		cfg.EmailAttr = "mail"
	}
	if cfg.NameAttr == "" {
		cfg.NameAttr = "cn"
	}
	if cfg.DefaultRole == "" {
		cfg.DefaultRole = "viewer"
	}
	return &LDAPClient{Config: cfg}
}

// Authenticate binds as the service account, searches the user, then rebinds
// as the user to validate the password. Directory errors collapse into
// ErrInvalidCredentials so callers cannot distinguish "no such user" from
// "wrong password" (account enumeration).
func (c *LDAPClient) Authenticate(ctx context.Context, username, password string) (*LDAPIdentity, error) {
	if username == "" || password == "" {
		return nil, ErrInvalidCredentials
	}
	dial := c.Dial
	if dial == nil {
		dial = func(url string, opts ...ldap.DialOpt) (ldapConn, error) {
			conn, err := ldap.DialURL(url, opts...)
			if err != nil {
				return nil, err
			}
			return conn, nil
		}
	}
	conn, err := dial(c.Config.URL, ldap.DialWithTLSConfig(&tls.Config{MinVersion: tls.VersionTLS12}))
	if err != nil {
		return nil, fmt.Errorf("ldap dial %s: %w", c.Config.URL, err)
	}
	defer conn.Close()
	if c.Config.StartTLS {
		if err := conn.StartTLS(&tls.Config{MinVersion: tls.VersionTLS12}); err != nil {
			return nil, fmt.Errorf("ldap starttls: %w", err)
		}
	}
	if c.Config.BindDN != "" {
		if err := conn.Bind(c.Config.BindDN, c.Config.BindPassword); err != nil {
			return nil, fmt.Errorf("ldap service bind: %w", err)
		}
	}
	filter := fmt.Sprintf(c.Config.UserFilter, ldap.EscapeFilter(username))
	res, err := conn.Search(ldap.NewSearchRequest(
		c.Config.BaseDN, ldap.ScopeWholeSubtree, ldap.NeverDerefAliases,
		2, 5, false, filter,
		[]string{"dn", c.Config.EmailAttr, c.Config.NameAttr}, nil,
	))
	if err != nil {
		return nil, fmt.Errorf("ldap search: %w", err)
	}
	if len(res.Entries) != 1 {
		return nil, ErrInvalidCredentials
	}
	entry := res.Entries[0]
	// 关键一步：以用户 DN + 密码重新 bind，验证凭证。
	if err := conn.Bind(entry.DN, password); err != nil {
		return nil, ErrInvalidCredentials
	}
	email := strings.TrimSpace(entry.GetAttributeValue(c.Config.EmailAttr))
	if email == "" {
		email = username
	}
	name := strings.TrimSpace(entry.GetAttributeValue(c.Config.NameAttr))
	if name == "" {
		name = username
	}
	return &LDAPIdentity{Email: email, DisplayName: name, DN: entry.DN}, nil
}

// LDAPIdentityProvider is implemented by the login service for LDAP users.
type LDAPUserProvisioner interface {
	// EnsureLDAPUser returns the local user for a directory identity,
	// creating it on first login with the configured default role.
	EnsureLDAPUser(ctx context.Context, email, name, roleCode string) (*UserRecord, error)
}
