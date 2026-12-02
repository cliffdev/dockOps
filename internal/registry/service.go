package registry

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/cliffdev/dockops/internal/crypto"
	"github.com/cliffdev/dockops/internal/db"
)

// Registry represents an image registry.
type Registry struct {
	ID      int64  `json:"id"`
	URL     string `json:"url"`
	Name    string `json:"name"`
	Account string `json:"account"`
	Enabled bool   `json:"enabled"`
}

// ConnectResult is returned by TestConnectivity.
type ConnectResult struct {
	Online    bool   `json:"online"`
	LatencyMS int64  `json:"latency_ms"`
	Error     string `json:"error,omitempty"`
}

// Service handles registry CRUD over pgx.
type Service struct {
	Pool   *db.Pool
	Cipher *crypto.Cipher
}

// NewPgService creates the production registry service.
func NewPgService(pool *db.Pool, cipher *crypto.Cipher) *Service {
	return &Service{Pool: pool, Cipher: cipher}
}

// List returns all registries.
func (s *Service) List(ctx context.Context) ([]*Registry, error) {
	if s == nil || s.Pool == nil {
		return nil, errors.New("registry service unavailable")
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT id, url, name, account, enabled FROM ops_registries ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Registry
	for rows.Next() {
		r := &Registry{}
		if err := rows.Scan(&r.ID, &r.URL, &r.Name, &r.Account, &r.Enabled); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// Create stores a new registry with an encrypted token.
func (s *Service) Create(ctx context.Context, url, name, account, token string) (int64, error) {
	if s == nil || s.Pool == nil {
		return 0, errors.New("registry service unavailable")
	}
	var tokenCipher []byte
	if token != "" {
		if s.Cipher == nil {
			return 0, errors.New("cipher unavailable: cannot store token")
		}
		var err error
		tokenCipher, err = s.Cipher.Seal([]byte(token))
		if err != nil {
			return 0, fmt.Errorf("encrypt token: %w", err)
		}
	}
	var id int64
	err := s.Pool.QueryRow(ctx,
		`INSERT INTO ops_registries (url, name, account, token_cipher) VALUES ($1,$2,$3,$4) RETURNING id`,
		url, name, account, tokenCipher).Scan(&id)
	return id, err
}

// Delete removes a registry.
func (s *Service) Delete(ctx context.Context, id int64) error {
	if s == nil || s.Pool == nil {
		return errors.New("registry service unavailable")
	}
	_, err := s.Pool.Exec(ctx, `DELETE FROM ops_registries WHERE id=$1`, id)
	return err
}

// Update modifies a registry (empty token keeps the stored credential).
func (s *Service) Update(ctx context.Context, id int64, url, name, account string, enabled bool, token string) error {
	if s == nil || s.Pool == nil {
		return errors.New("registry service unavailable")
	}
	var tokenCipher any
	if token != "" {
		if s.Cipher == nil {
			return errors.New("cipher unavailable: cannot store token")
		}
		sealed, err := s.Cipher.Seal([]byte(token))
		if err != nil {
			return fmt.Errorf("encrypt token: %w", err)
		}
		tokenCipher = sealed
	}
	_, err := s.Pool.Exec(ctx,
		`UPDATE ops_registries SET url=$1, name=$2, account=$3, enabled=$4, token_cipher=COALESCE($5, token_cipher) WHERE id=$6`,
		url, name, account, enabled, tokenCipher, id)
	return err
}

// Get returns one registry by id.
func (s *Service) Get(ctx context.Context, id int64) (*Registry, error) {
	if s == nil || s.Pool == nil {
		return nil, errors.New("registry service unavailable")
	}
	r := &Registry{}
	err := s.Pool.QueryRow(ctx,
		`SELECT id, url, name, account, enabled FROM ops_registries WHERE id=$1`, id).
		Scan(&r.ID, &r.URL, &r.Name, &r.Account, &r.Enabled)
	if err != nil {
		return nil, err
	}
	return r, nil
}

// TestConnectivity probes the registry's Docker Registry HTTP API v2
// endpoint (GET /v2/), authenticating with the stored token when present.
func (s *Service) TestConnectivity(ctx context.Context, id int64) (*ConnectResult, error) {
	if s == nil || s.Pool == nil {
		return nil, errors.New("registry service unavailable")
	}
	r, err := s.Get(ctx, id)
	if err != nil {
		return &ConnectResult{Online: false, Error: "registry not found"}, nil
	}

	client := &http.Client{Timeout: 10 * time.Second}
	if s.URLIsInsecure(r.URL) {
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	}
	url := strings.TrimSuffix(r.URL, "/") + "/v2/"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return &ConnectResult{Online: false, Error: err.Error()}, nil
	}
	if r.Account != "" && s.Cipher != nil {
		// token auth needs the decrypted credential; failures degrade to
		// anonymous probe (still proves network reachability)
		if token, err := s.decryptToken(ctx, id); err == nil && token != "" {
			req.SetBasicAuth(r.Account, token)
		}
	}

	start := time.Now()
	resp, err := client.Do(req)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return &ConnectResult{Online: false, LatencyMS: latency, Error: err.Error()}, nil
	}
	defer resp.Body.Close()
	// /v2/ answers 200 even anonymous on public registries; auth-required
	// registries answer 401 — either proves the endpoint is reachable.
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusUnauthorized {
		return &ConnectResult{Online: true, LatencyMS: latency}, nil
	}
	return &ConnectResult{Online: false, LatencyMS: latency,
		Error: fmt.Sprintf("unexpected HTTP %d", resp.StatusCode)}, nil
}

// URLIsInsecure reports whether the registry URL should skip TLS verification
// (self-signed/internal CA endpoints are common on private registries).
func (s *Service) URLIsInsecure(rawURL string) bool {
	return strings.HasPrefix(rawURL, "http://") || strings.Contains(rawURL, "localhost")
}

// CredentialsForHost implements CredentialStore: returns the account, sealed
// token and URL of the first enabled registry whose URL host matches refHost.
func (s *Service) CredentialsForHost(ctx context.Context, refHost string) (string, string, string, bool, error) {
	if s == nil || s.Pool == nil {
		return "", "", "", false, errors.New("registry service unavailable")
	}
	rows, err := s.Pool.Query(ctx,
		`SELECT account, token_cipher, url FROM ops_registries WHERE enabled = true ORDER BY id`)
	if err != nil {
		return "", "", "", false, fmt.Errorf("list registries: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var account string
		var tokenCipher []byte
		var regURL string
		if err := rows.Scan(&account, &tokenCipher, &regURL); err != nil {
			return "", "", "", false, fmt.Errorf("scan registry: %w", err)
		}
		if hostMatches(regURL, refHost) && account != "" && len(tokenCipher) > 0 {
			return account, string(tokenCipher), regURL, true, nil
		}
	}
	if err := rows.Err(); err != nil {
		return "", "", "", false, err
	}
	return "", "", "", false, nil
}

// CredentialsByID implements CredentialStore for an explicitly chosen registry.
func (s *Service) CredentialsByID(ctx context.Context, id int64) (string, string, string, bool, error) {
	if s == nil || s.Pool == nil {
		return "", "", "", false, errors.New("registry service unavailable")
	}
	var account string
	var tokenCipher []byte
	var regURL string
	err := s.Pool.QueryRow(ctx,
		`SELECT account, token_cipher, url FROM ops_registries WHERE id=$1 AND enabled = true`, id).
		Scan(&account, &tokenCipher, &regURL)
	if err != nil || account == "" || len(tokenCipher) == 0 {
		return "", "", "", false, nil
	}
	return account, string(tokenCipher), regURL, true, nil
}

// decryptToken returns the stored plaintext token for basic auth probes.
func (s *Service) decryptToken(ctx context.Context, id int64) (string, error) {
	if s.Cipher == nil {
		return "", errors.New("cipher unavailable")
	}
	var cipherText []byte
	err := s.Pool.QueryRow(ctx, `SELECT token_cipher FROM ops_registries WHERE id=$1`, id).Scan(&cipherText)
	if err != nil {
		return "", err
	}
	if len(cipherText) == 0 {
		return "", nil
	}
	plain, err := s.Cipher.Open(cipherText)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}
