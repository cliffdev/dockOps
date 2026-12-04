package auth

import (
	"context"
	"crypto/tls"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/go-ldap/ldap/v3"
)

// 阶段十七 P1-1：LDAP 认证与登录集成（fake 目录，无外部依赖）。

type fakeLDAPConn struct {
	searchEntries []*ldap.Entry
	bindUserErr   error
	userBindDN    string
	userBindPass  string
	searchFilter  string
	closed        bool
}

func (f *fakeLDAPConn) Bind(user, pass string) error {
	if user == "cn=svc,dc=corp,dc=local" {
		return nil // 服务账号
	}
	f.userBindDN, f.userBindPass = user, pass
	return f.bindUserErr
}
func (f *fakeLDAPConn) Search(req *ldap.SearchRequest) (*ldap.SearchResult, error) {
	f.searchFilter = req.Filter
	return &ldap.SearchResult{Entries: f.searchEntries}, nil
}
func (f *fakeLDAPConn) Close() error                 { f.closed = true; return nil }
func (f *fakeLDAPConn) StartTLS(_ *tls.Config) error { return nil }

func ldapEntry(email, name string) *ldap.Entry {
	e := &ldap.Entry{DN: "uid=alice,ou=people,dc=corp,dc=local"}
	e.Attributes = []*ldap.EntryAttribute{
		{Name: "mail", Values: []string{email}},
		{Name: "cn", Values: []string{name}},
	}
	return e
}

func newFakeLDAPClient(conn *fakeLDAPConn) *LDAPClient {
	return &LDAPClient{
		Config: LDAPConfig{
			URL: "ldap://ldap.corp.local:389", BaseDN: "dc=corp,dc=local",
			BindDN: "cn=svc,dc=corp,dc=local", BindPassword: "svcpass",
			UserFilter: "(uid=%s)", EmailAttr: "mail", NameAttr: "cn",
		},
		Dial: func(string, ...ldap.DialOpt) (ldapConn, error) { return conn, nil },
	}
}

func TestLDAPAuthenticateSuccess(t *testing.T) {
	conn := &fakeLDAPConn{searchEntries: []*ldap.Entry{ldapEntry("alice@corp.local", "Alice")}}
	ident, err := newFakeLDAPClient(conn).Authenticate(context.Background(), "alice", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if ident.Email != "alice@corp.local" || ident.DisplayName != "Alice" {
		t.Errorf("identity = %+v", ident)
	}
	if conn.userBindDN != "uid=alice,ou=people,dc=corp,dc=local" || conn.userBindPass != "secret" {
		t.Errorf("user bind = %q/%q", conn.userBindDN, conn.userBindPass)
	}
}

func TestLDAPAuthenticateWrongPassword(t *testing.T) {
	conn := &fakeLDAPConn{
		searchEntries: []*ldap.Entry{ldapEntry("alice@corp.local", "Alice")},
		bindUserErr:   errors.New("invalid credentials"),
	}
	_, err := newFakeLDAPClient(conn).Authenticate(context.Background(), "alice", "bad")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("err = %v, want ErrInvalidCredentials", err)
	}
}

func TestLDAPAuthenticateNoSuchUser(t *testing.T) {
	conn := &fakeLDAPConn{searchEntries: nil}
	_, err := newFakeLDAPClient(conn).Authenticate(context.Background(), "ghost", "x")
	if !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("err = %v, want ErrInvalidCredentials", err)
	}
}

// 用户名中的 LDAP 特殊字符必须转义（防过滤器注入）。
func TestLDAPAuthenticateEscapesFilter(t *testing.T) {
	conn := &fakeLDAPConn{searchEntries: []*ldap.Entry{ldapEntry("x@corp.local", "X")}}
	_, _ = newFakeLDAPClient(conn).Authenticate(context.Background(), "a*)(uid=*", "p")
	if strings.Contains(conn.searchFilter, "uid=*)") {
		t.Errorf("filter 未转义: %q", conn.searchFilter)
	}
	if !strings.Contains(conn.searchFilter, `\2a`) {
		t.Errorf("filter 应含转义后的 *: %q", conn.searchFilter)
	}
}

// ─── LoginService 集成 ───

type fakeLDAPAuthn struct {
	ident *LDAPIdentity
	err   error
}

func (f *fakeLDAPAuthn) Authenticate(context.Context, string, string) (*LDAPIdentity, error) {
	return f.ident, f.err
}

type fakeProvisioner struct {
	user    *UserRecord
	created bool
}

func (f *fakeProvisioner) EnsureLDAPUser(_ context.Context, email, name, roleCode string) (*UserRecord, error) {
	f.created = true
	if f.user == nil {
		f.user = &UserRecord{ID: 42, Name: name, Email: email, Role: "只读访客", RoleCode: roleCode, Enabled: true}
	}
	return f.user, nil
}

type ldapTestRepo struct {
	users map[string]*UserRecord
}

func (r *ldapTestRepo) GetByEmail(_ context.Context, email string) (*UserRecord, error) {
	return r.users[email], nil
}
func (r *ldapTestRepo) GetByID(_ context.Context, id int64) (*UserRecord, error) {
	for _, u := range r.users {
		if u.ID == id {
			return u, nil
		}
	}
	return nil, nil
}

func newLDAPLoginService(t *testing.T, repo *ldapTestRepo, authn *fakeLDAPAuthn, prov *fakeProvisioner) *LoginService {
	t.Helper()
	mgr := NewJWTManager(make([]byte, 32), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))
	svc.SetLDAP(authn, prov, "viewer")
	return svc
}

// 目录用户首次登录：本地无账号 → LDAP 通过 → 自动建号并发 token。
func TestLoginLDAPProvisionsFirstLogin(t *testing.T) {
	repo := &ldapTestRepo{users: map[string]*UserRecord{}}
	authn := &fakeLDAPAuthn{ident: &LDAPIdentity{Email: "bob@corp.local", DisplayName: "Bob"}}
	prov := &fakeProvisioner{}
	svc := newLDAPLoginService(t, repo, authn, prov)

	res, err := svc.Login(context.Background(), "bob@corp.local", "dirpass", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if !prov.created {
		t.Error("首次 LDAP 登录应自动建本地用户")
	}
	if res.AccessToken == "" || res.RefreshToken == "" || res.UserID != 42 {
		t.Errorf("result = %+v", res)
	}
}

// 本地用户存在但密码错误（例如 AD 改密后本地哈希过期）→ 尝试 LDAP。
func TestLoginLDAPFallbackForExistingUser(t *testing.T) {
	repo := &ldapTestRepo{users: map[string]*UserRecord{
		"alice@corp.local": {ID: 7, Name: "Alice", Email: "alice@corp.local", Role: "运维工程师", RoleCode: "ops",
			PasswordHash: "$2a$10$invalidhashinvalidhashinvalidhashinvalidhashinvalidha", Enabled: true},
	}}
	authn := &fakeLDAPAuthn{ident: &LDAPIdentity{Email: "alice@corp.local", DisplayName: "Alice"}}
	prov := &fakeProvisioner{}
	svc := newLDAPLoginService(t, repo, authn, prov)

	res, err := svc.Login(context.Background(), "alice@corp.local", "dirpass", "127.0.0.1")
	if err != nil {
		t.Fatal(err)
	}
	if prov.created {
		t.Error("已有本地用户不应重复建号")
	}
	if res.UserID != 7 || res.Role != "运维工程师" {
		t.Errorf("result = %+v, want local user identity", res)
	}
}

// 停用账号即使 LDAP 认证通过也必须拒绝。
func TestLoginLDAPRejectsDisabledUser(t *testing.T) {
	repo := &ldapTestRepo{users: map[string]*UserRecord{
		"alice@corp.local": {ID: 7, Name: "Alice", Email: "alice@corp.local", Enabled: false},
	}}
	authn := &fakeLDAPAuthn{ident: &LDAPIdentity{Email: "alice@corp.local"}}
	svc := newLDAPLoginService(t, repo, authn, &fakeProvisioner{})
	if _, err := svc.Login(context.Background(), "alice@corp.local", "dirpass", "127.0.0.1"); !errors.Is(err, ErrUserDisabled) {
		t.Errorf("err = %v, want ErrUserDisabled", err)
	}
}

// 目录不可用（连接错误）不等于凭证错误，必须原样上报。
func TestLoginLDAPUnavailableErrorPropagates(t *testing.T) {
	repo := &ldapTestRepo{users: map[string]*UserRecord{}}
	authn := &fakeLDAPAuthn{err: errors.New("ldap dial: connection refused")}
	svc := newLDAPLoginService(t, repo, authn, &fakeProvisioner{})
	_, err := svc.Login(context.Background(), "bob@corp.local", "x", "127.0.0.1")
	if err == nil || errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("err = %v, want directory error（不能伪装成凭证错误）", err)
	}
}

// 本地密码正确时优先本地认证，不触达目录。
func TestLoginLocalPasswordSkipsLDAP(t *testing.T) {
	hash, _ := bcryptGenerate([]byte("localpass"))
	repo := &ldapTestRepo{users: map[string]*UserRecord{
		"admin@dockops.local": {ID: 1, Name: "Admin", Email: "admin@dockops.local", Role: "系统管理员", RoleCode: "admin",
			PasswordHash: string(hash), Enabled: true},
	}}
	authn := &fakeLDAPAuthn{err: errors.New("must not be called")}
	svc := newLDAPLoginService(t, repo, authn, &fakeProvisioner{})
	if _, err := svc.Login(context.Background(), "admin@dockops.local", "localpass", "127.0.0.1"); err != nil {
		t.Fatalf("本地认证失败: %v", err)
	}
}
