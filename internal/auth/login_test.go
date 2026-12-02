package auth

import (
	"context"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/pquerna/otp/totp"
)

// mockUserRepo implements UserRepository for testing.
type mockUserRepo struct {
	users map[string]*UserRecord // keyed by email
	byID  map[int64]*UserRecord
}

func newMockRepo() *mockUserRepo {
	return &mockUserRepo{users: make(map[string]*UserRecord), byID: make(map[int64]*UserRecord)}
}

func (r *mockUserRepo) GetByEmail(ctx context.Context, email string) (*UserRecord, error) {
	return r.users[email], nil
}

func (r *mockUserRepo) GetByID(ctx context.Context, id int64) (*UserRecord, error) {
	return r.byID[id], nil
}

func testBcryptHash(t *testing.T, password string) string {
	t.Helper()
	hash, err := bcryptGenerate([]byte(password))
	if err != nil {
		t.Fatalf("bcrypt: %v", err)
	}
	return string(hash)
}

func TestLoginPasswordCorrect(t *testing.T) {
	repo := newMockRepo()
	repo.users["admin@dockops.local"] = &UserRecord{
		ID: 1, Name: "管理员", Email: "admin@dockops.local",
		PasswordHash: testBcryptHash(t, "Admin@123"), Enabled: true,
	}
	repo.byID[1] = repo.users["admin@dockops.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	result, err := svc.Login(context.Background(), "admin@dockops.local", "Admin@123", "127.0.0.1")
	if err != nil {
		t.Fatalf("Login() error: %v", err)
	}
	if result.Need2FA {
		t.Error("should not need 2FA when TOTP not enabled")
	}
	if result.AccessToken == "" {
		t.Error("access token should not be empty")
	}
	if result.RefreshToken == "" {
		t.Error("refresh token should not be empty")
	}
}

func TestLoginPasswordWrong(t *testing.T) {
	repo := newMockRepo()
	repo.users["admin@dockops.local"] = &UserRecord{
		ID: 1, Name: "管理员", Email: "admin@dockops.local",
		PasswordHash: testBcryptHash(t, "Admin@123"), Enabled: true,
	}
	repo.byID[1] = repo.users["admin@dockops.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	_, err := svc.Login(context.Background(), "admin@dockops.local", "WrongPass1", "127.0.0.1")
	if err != ErrInvalidCredentials {
		t.Errorf("err = %v, want ErrInvalidCredentials", err)
	}
}

func TestLoginUserNotFound(t *testing.T) {
	repo := newMockRepo()
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	_, err := svc.Login(context.Background(), "nobody@x.local", "SomePass1", "127.0.0.1")
	if err != ErrInvalidCredentials {
		t.Errorf("err = %v, want ErrInvalidCredentials", err)
	}
}

func TestLoginDisabledUser(t *testing.T) {
	repo := newMockRepo()
	repo.users["d@x.local"] = &UserRecord{
		ID: 2, Name: "disabled", Email: "d@x.local",
		PasswordHash: testBcryptHash(t, "SomePass1"), Enabled: false,
	}
	repo.byID[2] = repo.users["d@x.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	_, err := svc.Login(context.Background(), "d@x.local", "SomePass1", "127.0.0.1")
	if err != ErrUserDisabled {
		t.Errorf("err = %v, want ErrUserDisabled", err)
	}
}

func TestLoginNeed2FA(t *testing.T) {
	repo := newMockRepo()
	repo.users["2fa@x.local"] = &UserRecord{
		ID: 3, Name: "2fa-user", Email: "2fa@x.local",
		PasswordHash: testBcryptHash(t, "SomePass1"),
		TOTPSecret:   []byte("JBSWY3DPEHPK3PXP"), // plaintext for test
		Enabled:      true,
	}
	repo.byID[3] = repo.users["2fa@x.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	result, err := svc.Login(context.Background(), "2fa@x.local", "SomePass1", "127.0.0.1")
	if err != nil {
		t.Fatalf("Login() error: %v", err)
	}
	if !result.Need2FA {
		t.Error("should need 2FA when TOTP is set")
	}
	if result.ChallengeID == "" {
		t.Error("ChallengeID should not be empty")
	}
}

func TestVerifyChallengeExpired(t *testing.T) {
	repo := newMockRepo()
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	svc.mu.Lock()
	svc.challenges["expired"] = &LoginChallenge{
		ChallengeID: "expired",
		UserID:      1,
		Expiry:      time.Now().Add(-1 * time.Minute),
	}
	svc.mu.Unlock()

	_, err := svc.VerifyChallenge(context.Background(), "expired", "123456")
	if err != ErrChallengeExpired {
		t.Errorf("err = %v, want ErrChallengeExpired", err)
	}
}

func TestVerifyChallengeUnknown(t *testing.T) {
	repo := newMockRepo()
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))

	_, err := svc.VerifyChallenge(context.Background(), "nonexistent", "123456")
	if err != ErrChallengeExpired {
		t.Errorf("err = %v, want ErrChallengeExpired", err)
	}
}

// P0-3: TOTP secret stored as AES-256-GCM ciphertext must be decrypted before
// validation; plaintext secrets (tests without cipher) keep working.
func TestVerifyChallengeDecryptsSealedTOTPSecret(t *testing.T) {
	repo := newMockRepo()
	secret := []byte("JBSWY3DPEHPK3PXP") // valid TOTP base32 secret
	sealed, err := cryptoSeal(t, secret)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	code := totpCode(t, secret)

	repo.users["sealed@x.local"] = &UserRecord{
		ID: 9, Name: "sealed-2fa", Email: "sealed@x.local",
		PasswordHash: testBcryptHash(t, "SomePass1"),
		TOTPSecret:   sealed,
		Enabled:      true,
	}
	repo.byID[9] = repo.users["sealed@x.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginServiceWithCipher(repo, mgr, NewRefreshStore(mgr), cryptoTestCipher(t))

	result, err := svc.Login(context.Background(), "sealed@x.local", "SomePass1", "127.0.0.1")
	if err != nil {
		t.Fatalf("Login() error: %v", err)
	}
	if !result.Need2FA {
		t.Fatal("should need 2FA")
	}

	verified, err := svc.VerifyChallenge(context.Background(), result.ChallengeID, code)
	if err != nil {
		t.Fatalf("VerifyChallenge with sealed secret must succeed, got: %v", err)
	}
	if verified.AccessToken == "" {
		t.Error("access token should be issued after 2FA")
	}
}

func TestVerifyChallengeRejectsWrongCodeWithSealedSecret(t *testing.T) {
	repo := newMockRepo()
	secret := []byte("JBSWY3DPEHPK3PXP")
	sealed, _ := cryptoSeal(t, secret)

	repo.users["sealed@x.local"] = &UserRecord{
		ID: 9, Name: "sealed-2fa", Email: "sealed@x.local",
		PasswordHash: testBcryptHash(t, "SomePass1"),
		TOTPSecret:   sealed,
		Enabled:      true,
	}
	repo.byID[9] = repo.users["sealed@x.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginServiceWithCipher(repo, mgr, NewRefreshStore(mgr), cryptoTestCipher(t))

	result, _ := svc.Login(context.Background(), "sealed@x.local", "SomePass1", "127.0.0.1")
	if _, err := svc.VerifyChallenge(context.Background(), result.ChallengeID, "000000"); err != ErrInvalid2FA {
		t.Errorf("err = %v, want ErrInvalid2FA", err)
	}
}

func cryptoTestCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	c, err := crypto.New([]byte("0123456789abcdef0123456789abcdef")) // 32 bytes
	if err != nil {
		t.Fatalf("crypto.New: %v", err)
	}
	return c
}

func cryptoSeal(t *testing.T, plain []byte) ([]byte, error) {
	t.Helper()
	return cryptoTestCipher(t).Seal(plain)
}

func totpCode(t *testing.T, secret []byte) string {
	t.Helper()
	code, err := totp.GenerateCode(string(secret), time.Now())
	if err != nil {
		t.Fatalf("totp code: %v", err)
	}
	return code
}

// L9: the 2FA login challenge lifetime was hard-coded to 5 minutes, so an
// operator could not tighten it for a high-security deployment.
func TestLoginChallengeTTLConfigurable(t *testing.T) {
	repo := newMockRepo()
	repo.users["ttl@x.local"] = &UserRecord{
		ID: 7, Name: "ttl-user", Email: "ttl@x.local",
		PasswordHash: testBcryptHash(t, "SomePass1"),
		TOTPSecret:   []byte("JBSWY3DPEHPK3PXP"),
		Enabled:      true,
	}
	repo.byID[7] = repo.users["ttl@x.local"]

	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	svc := NewLoginService(repo, mgr, NewRefreshStore(mgr))
	svc.SetChallengeTTL(10 * time.Millisecond)

	res, err := svc.Login(context.Background(), "ttl@x.local", "SomePass1", "127.0.0.1")
	if err != nil || !res.Need2FA {
		t.Fatalf("Login() = %+v, %v", res, err)
	}
	time.Sleep(20 * time.Millisecond)
	if _, err := svc.VerifyChallenge(context.Background(), res.ChallengeID, "123456"); err != ErrChallengeExpired {
		t.Fatalf("VerifyChallenge after custom TTL err = %v, want ErrChallengeExpired", err)
	}
}

// L9: challenge ids must stay 128-bit hex; a short or empty id would be
// guessable.
func TestGenerateChallengeIDFormat(t *testing.T) {
	seen := make(map[string]bool)
	for i := 0; i < 64; i++ {
		id, err := generateChallengeID()
		if err != nil {
			t.Fatalf("generateChallengeID: %v", err)
		}
		if len(id) != 32 {
			t.Fatalf("id length = %d, want 32 hex chars (%q)", len(id), id)
		}
		if seen[id] {
			t.Fatalf("duplicate challenge id %q", id)
		}
		seen[id] = true
	}
}
