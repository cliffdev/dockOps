package auth

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/totp"
)

var (
	// ErrInvalidEnrollment is returned when an enrollment id is unknown,
	// belongs to another user, expired, or already consumed.
	ErrInvalidEnrollment = errors.New("invalid or expired 2FA enrollment")
	// ErrTOTPNotEnabled is returned when disabling/verifying without a bound secret.
	ErrTOTPNotEnabled = errors.New("2FA is not enabled for this user")
)

// TOTPStore persists the sealed TOTP secret for a user. nil/empty means 2FA
// is not enabled. The auth package never sees plaintext at rest.
type TOTPStore interface {
	TOTPSecret(ctx context.Context, userID int64) ([]byte, error)
	SetTOTPSecret(ctx context.Context, userID int64, sealed []byte) error
}

// Enrollment is the one-time secret shown to the user for authenticator setup.
type Enrollment struct {
	EnrollmentID string `json:"enrollment_id"`
	Secret       string `json:"secret"`
	OTPAuthURL   string `json:"otpauth_url"`
}

type pendingEnrollment struct {
	UserID int64
	Secret string // plaintext, memory-only until the user proves possession
	Expiry time.Time
}

// TOTPService manages TOTP enrollment/binding and verification. Enrollment is
// two-phase: Enroll generates a secret but persists nothing; Confirm writes the
// AES-256-GCM sealed secret only after a valid code proves the user scanned it.
type TOTPService struct {
	store   TOTPStore
	cipher  *crypto.Cipher
	issuer  string
	ttl     time.Duration
	mu      sync.Mutex
	pending map[string]*pendingEnrollment
}

// NewTOTPService creates the service with a production cipher and issuer name.
func NewTOTPService(store TOTPStore, cipher *crypto.Cipher) *TOTPService {
	return NewTOTPServiceWithIssuer(store, cipher, "DockOps")
}

// NewTOTPServiceWithIssuer allows customizing the authenticator label.
func NewTOTPServiceWithIssuer(store TOTPStore, cipher *crypto.Cipher, issuer string) *TOTPService {
	return &TOTPService{
		store:   store,
		cipher:  cipher,
		issuer:  issuer,
		ttl:     5 * time.Minute,
		pending: make(map[string]*pendingEnrollment),
	}
}

// SetTTL overrides the enrollment lifetime (tests / configuration).
func (s *TOTPService) SetTTL(ttl time.Duration) {
	if ttl > 0 {
		s.ttl = ttl
	}
}

// Enroll generates a new TOTP secret and returns its otpauth provisioning URI
// (suitable for a QR code) plus the raw secret for manual entry. Nothing is
// persisted until Confirm succeeds — a half-scanned enrollment cannot lock the
// user out of their account.
func (s *TOTPService) Enroll(ctx context.Context, userID int64, account string) (*Enrollment, error) {
	if s.cipher == nil {
		return nil, errors.New("cipher unavailable: cannot enroll 2FA")
	}
	key, err := totp.Generate(totp.GenerateOpts{
		Issuer:      s.issuer,
		AccountName: account,
		Period:      30,
		Digits:      otp.DigitsSix,
		Algorithm:   otp.AlgorithmSHA1,
	})
	if err != nil {
		return nil, fmt.Errorf("generate totp secret: %w", err)
	}
	enrollmentID, err := generateChallengeID()
	if err != nil {
		return nil, fmt.Errorf("issue 2FA enrollment: %w", err)
	}
	s.mu.Lock()
	s.pending[enrollmentID] = &pendingEnrollment{
		UserID: userID,
		Secret: key.Secret(),
		Expiry: time.Now().Add(s.ttl),
	}
	s.mu.Unlock()
	return &Enrollment{
		EnrollmentID: enrollmentID,
		Secret:       key.Secret(),
		OTPAuthURL:   key.URL(),
	}, nil
}

// Confirm consumes an enrollment after the user supplies a valid TOTP code,
// sealing and persisting the secret. The enrollment is user-scoped and
// single-use: a replayed or cross-user id is rejected.
func (s *TOTPService) Confirm(ctx context.Context, userID int64, enrollmentID, code string) error {
	s.mu.Lock()
	p, ok := s.pending[enrollmentID]
	expired := ok && time.Now().After(p.Expiry)
	if expired {
		delete(s.pending, enrollmentID)
	}
	s.mu.Unlock()
	if !ok || expired || code == "" {
		return ErrInvalidEnrollment
	}
	// A foreign enrollment id is rejected without consuming it: the rightful
	// owner must still be able to finish binding.
	if p.UserID != userID {
		return ErrInvalidEnrollment
	}
	// A wrong code does not burn the enrollment (a single mistyped digit
	// must not force a re-scan); the id is 128-bit random so brute force is
	// impractical. Success consumes it below.
	if !totp.Validate(code, p.Secret) {
		return ErrInvalid2FA
	}
	s.mu.Lock()
	if _, still := s.pending[enrollmentID]; still {
		delete(s.pending, enrollmentID)
	}
	s.mu.Unlock()
	sealed, err := s.cipher.Seal([]byte(p.Secret))
	if err != nil {
		return fmt.Errorf("seal totp secret: %w", err)
	}
	if err := s.store.SetTOTPSecret(ctx, userID, sealed); err != nil {
		return fmt.Errorf("persist totp secret: %w", err)
	}
	return nil
}

// Status reports whether a TOTP secret is bound to the user.
func (s *TOTPService) Status(ctx context.Context, userID int64) (bool, error) {
	secret, err := s.store.TOTPSecret(ctx, userID)
	if err != nil {
		return false, err
	}
	return len(secret) > 0, nil
}

// Verify validates a code against the stored (sealed) secret.
func (s *TOTPService) Verify(ctx context.Context, userID int64, code string) bool {
	if s.cipher == nil || code == "" {
		return false
	}
	secret, err := s.store.TOTPSecret(ctx, userID)
	if err != nil || len(secret) == 0 {
		return false
	}
	plain, err := s.cipher.Open(secret)
	if err != nil {
		return false
	}
	return totp.Validate(code, string(plain))
}

// Disable removes 2FA after verifying the current code. This prevents an
// attacker with a stolen session from silently downgrading the account.
func (s *TOTPService) Disable(ctx context.Context, userID int64, code string) error {
	enabled, err := s.Status(ctx, userID)
	if err != nil {
		return err
	}
	if !enabled {
		return ErrTOTPNotEnabled
	}
	if !s.Verify(ctx, userID, code) {
		return ErrInvalid2FA
	}
	if err := s.store.SetTOTPSecret(ctx, userID, nil); err != nil {
		return fmt.Errorf("clear totp secret: %w", err)
	}
	return nil
}

// OTPAuthURL builds a provisioning URI for a secret (used by handlers/tests).
func OTPAuthURL(issuer, account, secret string) string {
	u := &url.URL{
		Scheme: "otpauth",
		Host:   "totp",
		Path:   "/" + issuer + ":" + account,
	}
	q := u.Query()
	q.Set("secret", secret)
	q.Set("issuer", issuer)
	q.Set("algorithm", "SHA1")
	q.Set("digits", "6")
	q.Set("period", "30")
	u.RawQuery = q.Encode()
	return u.String()
}
