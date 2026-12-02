package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/cliffdev/dockops/internal/crypto"
)

// credential is the decrypted triple needed to build Docker's registry auth.
// token is AES-256-GCM ciphertext at rest; plaintext exists only in memory.
type credential struct {
	account, token, url string
}

// CredentialStore abstracts credential lookup so the resolver is unit-testable
// without a database. The production implementation is registry.Service.
type CredentialStore interface {
	CredentialsForHost(ctx context.Context, host string) (account, token, registryURL string, found bool, err error)
	CredentialsByID(ctx context.Context, id int64) (account, token, registryURL string, found bool, err error)
}

// AuthResolver turns a stored registry credential into Docker's base64-encoded
// auth config (X-Registry-Auth). Errors never contain the token/account.
type AuthResolver struct {
	store  CredentialStore
	cipher *crypto.Cipher
}

func NewAuthResolver(store CredentialStore, cipher *crypto.Cipher) *AuthResolver {
	return &AuthResolver{store: store, cipher: cipher}
}

// HostFromRef extracts the registry host from an image reference. A reference
// without a slash (or with a single segment that is not host-like) targets
// Docker Hub. Registries with explicit ports are preserved.
func HostFromRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "docker.io"
	}
	i := strings.Index(ref, "/")
	if i < 0 {
		// No path segment: "nginx:1.25" is image:tag on Docker Hub, not a
		// host:port. Only a slash-qualified first component can be a registry.
		return "docker.io"
	}
	first := ref[:i]
	// A first segment without a dot/colon and not localhost is a Docker Hub
	// namespace ("library/nginx"), not a registry host.
	if !strings.Contains(first, ".") && !strings.Contains(first, ":") && first != "localhost" {
		return "docker.io"
	}
	return first
}

// hostMatches compares a ref host with a registry URL host, tolerating a
// scheme prefix and a trailing path in the stored URL.
func hostMatches(registryURL, host string) bool {
	u := registryURL
	if strings.Contains(u, "://") {
		if parsed, err := url.Parse(u); err == nil {
			u = parsed.Host
		} else {
			return false
		}
	}
	u = strings.TrimSuffix(strings.TrimSpace(u), "/")
	return strings.EqualFold(u, host)
}

// AuthForRef returns the Docker auth config for a registry matching the image
// reference's host, or "" for anonymous pulls.
func (r *AuthResolver) AuthForRef(ctx context.Context, ref string) (string, error) {
	if r == nil || r.store == nil {
		return "", nil
	}
	host := HostFromRef(ref)
	account, token, registryURL, found, err := r.store.CredentialsForHost(ctx, host)
	if err != nil {
		return "", fmt.Errorf("registry credential lookup failed")
	}
	if !found || account == "" || token == "" {
		return "", nil
	}
	return encodeDockerAuth(r.cipher, account, token, registryURL)
}

// AuthForRegistry returns the auth config for an explicitly selected registry
// id. Unknown ids degrade to anonymous pulls.
func (r *AuthResolver) AuthForRegistry(ctx context.Context, id int64) (string, error) {
	if r == nil || r.store == nil || id == 0 {
		return "", nil
	}
	account, token, registryURL, found, err := r.store.CredentialsByID(ctx, id)
	if err != nil {
		return "", fmt.Errorf("registry credential lookup failed")
	}
	if !found || account == "" || token == "" {
		return "", nil
	}
	return encodeDockerAuth(r.cipher, account, token, registryURL)
}

func encodeDockerAuth(cipher *crypto.Cipher, account, sealedToken, registryURL string) (string, error) {
	if cipher == nil {
		return "", fmt.Errorf("cipher unavailable for registry auth")
	}
	plain, err := cipher.Open([]byte(sealedToken))
	if err != nil {
		// Never include the ciphertext or its contents in the error.
		return "", fmt.Errorf("cannot decrypt registry credential")
	}
	server := registryURL
	if parsed, perr := url.Parse(registryURL); perr == nil && parsed.Host != "" {
		server = parsed.Host
	}
	cfg := map[string]string{
		"username":      account,
		"password":      string(plain),
		"serveraddress": server,
	}
	raw, err := json.Marshal(cfg)
	if err != nil {
		return "", fmt.Errorf("encode registry auth: %w", err)
	}
	return base64.StdEncoding.EncodeToString(raw), nil
}
