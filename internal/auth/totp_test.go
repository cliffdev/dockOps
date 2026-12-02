package auth

import (
	"context"
	"encoding/base32"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/pquerna/otp/totp"
)

func testCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	c, err := crypto.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// memoryTOTPStore implements TOTPStore for unit tests.
type memoryTOTPStore struct {
	secrets map[int64][]byte
	failErr error
}

func (m *memoryTOTPStore) TOTPSecret(ctx context.Context, userID int64) ([]byte, error) {
	if m.failErr != nil {
		return nil, m.failErr
	}
	return m.secrets[userID], nil
}
func (m *memoryTOTPStore) SetTOTPSecret(ctx context.Context, userID int64, sealed []byte) error {
	if m.failErr != nil {
		return m.failErr
	}
	if m.secrets == nil {
		m.secrets = map[int64][]byte{}
	}
	m.secrets[userID] = sealed
	return nil
}

func codeFor(t *testing.T, secret string) string {
	t.Helper()
	code, err := totp.GenerateCode(secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	return code
}

func TestTOTPEnrollReturnsSecretAndURI(t *testing.T) {
	store := &memoryTOTPStore{secrets: map[int64][]byte{}}
	svc := NewTOTPService(store, testCipher(t))
	res, err := svc.Enroll(context.Background(), 7, "alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if res == nil || res.Secret == "" || res.OTPAuthURL == "" || res.EnrollmentID == "" {
		t.Fatalf("incomplete enrollment: %+v", res)
	}
	// secret must be valid base32 and the URI must carry it (for QR scan).
	if _, err := base32.StdEncoding.DecodeString(strings.ToUpper(res.Secret)); err != nil {
		t.Fatalf("secret not base32: %v", err)
	}
	if !strings.HasPrefix(res.OTPAuthURL, "otpauth://totp/") {
		t.Fatalf("bad otpauth url: %s", res.OTPAuthURL)
	}
	if !strings.Contains(res.OTPAuthURL, res.Secret) {
		t.Errorf("otpauth URL missing secret")
	}
	// Enroll alone must NOT persist anything — binding happens on confirm.
	if len(store.secrets[7]) != 0 {
		t.Errorf("enroll must not persist secret before confirm")
	}
}

func TestTOTPConfirmBindsOnlyWithValidCode(t *testing.T) {
	store := &memoryTOTPStore{secrets: map[int64][]byte{}}
	svc := NewTOTPService(store, testCipher(t))
	res, _ := svc.Enroll(context.Background(), 7, "alice@example.com")

	if err := svc.Confirm(context.Background(), 7, res.EnrollmentID, "000000"); err == nil {
		t.Fatal("confirm with wrong code should fail")
	}
	if len(store.secrets[7]) != 0 {
		t.Fatal("wrong code must not persist secret")
	}

	if err := svc.Confirm(context.Background(), 7, res.EnrollmentID, codeFor(t, res.Secret)); err != nil {
		t.Fatalf("confirm with valid code: %v", err)
	}
	sealed := store.secrets[7]
	if len(sealed) == 0 {
		t.Fatal("valid confirm must persist sealed secret")
	}
	if string(sealed) == res.Secret {
		t.Error("secret must be encrypted at rest")
	}
}

func TestTOTPConfirmEnrollmentIsSingleUseAndUserScoped(t *testing.T) {
	store := &memoryTOTPStore{secrets: map[int64][]byte{}}
	svc := NewTOTPService(store, testCipher(t))
	res, _ := svc.Enroll(context.Background(), 7, "alice@example.com")
	code := codeFor(t, res.Secret)

	// Another user must not be able to consume this enrollment.
	if err := svc.Confirm(context.Background(), 8, res.EnrollmentID, code); !errors.Is(err, ErrInvalidEnrollment) {
		t.Fatalf("cross-user confirm = %v, want ErrInvalidEnrollment", err)
	}
	if err := svc.Confirm(context.Background(), 7, res.EnrollmentID, code); err != nil {
		t.Fatalf("owner confirm: %v", err)
	}
	if err := svc.Confirm(context.Background(), 7, res.EnrollmentID, code); !errors.Is(err, ErrInvalidEnrollment) {
		t.Fatalf("replayed confirm = %v, want ErrInvalidEnrollment", err)
	}
}

func TestTOTPStatusAndDisable(t *testing.T) {
	store := &memoryTOTPStore{secrets: map[int64][]byte{}}
	c := testCipher(t)
	svc := NewTOTPService(store, c)
	ctx := context.Background()

	enabled, err := svc.Status(ctx, 7)
	if err != nil || enabled {
		t.Fatalf("initial status = %v,%v", enabled, err)
	}
	res, _ := svc.Enroll(ctx, 7, "alice@example.com")
	_ = svc.Confirm(ctx, 7, res.EnrollmentID, codeFor(t, res.Secret))
	enabled, _ = svc.Status(ctx, 7)
	if !enabled {
		t.Fatal("status should be enabled after confirm")
	}
	// Disable requires the current valid code.
	if err := svc.Disable(ctx, 7, "000000"); !errors.Is(err, ErrInvalid2FA) {
		t.Fatalf("disable wrong code = %v", err)
	}
	if err := svc.Disable(ctx, 7, codeFor(t, res.Secret)); err != nil {
		t.Fatalf("disable valid code: %v", err)
	}
	enabled, _ = svc.Status(ctx, 7)
	if enabled {
		t.Fatal("status should be disabled")
	}
}

func TestTOTPConfirmExpiredEnrollment(t *testing.T) {
	store := &memoryTOTPStore{secrets: map[int64][]byte{}}
	svc := NewTOTPService(store, testCipher(t))
	svc.SetTTL(20 * time.Millisecond)
	res, _ := svc.Enroll(context.Background(), 7, "alice@example.com")
	time.Sleep(40 * time.Millisecond)
	if err := svc.Confirm(context.Background(), 7, res.EnrollmentID, codeFor(t, res.Secret)); !errors.Is(err, ErrInvalidEnrollment) {
		t.Fatalf("expired confirm = %v", err)
	}
}

func TestTOTPVerifyUsesStoredSecret(t *testing.T) {
	store := &memoryTOTPStore{secrets: map[int64][]byte{}}
	c := testCipher(t)
	svc := NewTOTPService(store, c)
	ctx := context.Background()
	res, _ := svc.Enroll(ctx, 7, "alice@example.com")
	_ = svc.Confirm(ctx, 7, res.EnrollmentID, codeFor(t, res.Secret))
	if !svc.Verify(ctx, 7, codeFor(t, res.Secret)) {
		t.Fatal("Verify should accept a valid code for a bound account")
	}
	if svc.Verify(ctx, 7, "000000") {
		t.Fatal("Verify should reject a wrong code")
	}
}
