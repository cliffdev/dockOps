package registry

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/cliffdev/dockops/internal/crypto"
)

func authCipher(t *testing.T) *crypto.Cipher {
	t.Helper()
	c, err := crypto.New(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// fakeCredentialStore implements CredentialsForHost / CredentialsByID.
type fakeCredentialStore struct {
	byHost map[string]credential
	byID   map[int64]credential
	fail   error
}

func (f *fakeCredentialStore) CredentialsForHost(ctx context.Context, host string) (string, string, string, bool, error) {
	if f.fail != nil {
		return "", "", "", false, f.fail
	}
	c, ok := f.byHost[host]
	return c.account, c.token, c.url, ok, nil
}
func (f *fakeCredentialStore) CredentialsByID(ctx context.Context, id int64) (string, string, string, bool, error) {
	if f.fail != nil {
		return "", "", "", false, f.fail
	}
	c, ok := f.byID[id]
	return c.account, c.token, c.url, ok, nil
}

func decodeAuth(t *testing.T, encoded string) map[string]string {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("auth not base64: %v", err)
	}
	var m map[string]string
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("auth not json: %v", err)
	}
	return m
}

func TestHostFromRef(t *testing.T) {
	cases := map[string]string{
		"nginx:1.25":                        "docker.io",
		"library/nginx:latest":              "docker.io",
		"registry.example.com/team/app:v1":  "registry.example.com",
		"localhost:5000/myimg":              "localhost:5000",
		"registry.example.com:5000/a/b:tag": "registry.example.com:5000",
	}
	for ref, want := range cases {
		if got := HostFromRef(ref); got != want {
			t.Errorf("HostFromRef(%q) = %q, want %q", ref, got, want)
		}
	}
}

func TestAuthForRefReturnsEmptyWhenNoRegistry(t *testing.T) {
	resolver := NewAuthResolver(&fakeCredentialStore{byHost: map[string]credential{}}, authCipher(t))
	auth, err := resolver.AuthForRef(context.Background(), "nginx:latest")
	if err != nil || auth != "" {
		t.Fatalf("auth = %q,%v; want empty", auth, err)
	}
}

func TestAuthForRefEncodesStoredCredential(t *testing.T) {
	c := authCipher(t)
	sealed, _ := c.Seal([]byte("s3cr3t"))
	store := &fakeCredentialStore{byHost: map[string]credential{
		"registry.example.com": {account: "bot", token: string(sealed), url: "https://registry.example.com"},
	}}
	resolver := NewAuthResolver(store, c)
	auth, err := resolver.AuthForRef(context.Background(), "registry.example.com/team/app:v1")
	if err != nil {
		t.Fatal(err)
	}
	m := decodeAuth(t, auth)
	if m["username"] != "bot" || m["password"] != "s3cr3t" {
		t.Fatalf("decoded auth = %+v", m)
	}
	if m["serveraddress"] != "registry.example.com" {
		t.Fatalf("serveraddress = %q", m["serveraddress"])
	}
}

func TestAuthForRefExplicitID(t *testing.T) {
	c := authCipher(t)
	sealed, _ := c.Seal([]byte("tok"))
	store := &fakeCredentialStore{byID: map[int64]credential{
		7: {account: "svc", token: string(sealed), url: "https://r.internal"},
	}}
	resolver := NewAuthResolver(store, c)
	auth, err := resolver.AuthForRegistry(context.Background(), 7)
	if err != nil {
		t.Fatal(err)
	}
	m := decodeAuth(t, auth)
	if m["username"] != "svc" || m["password"] != "tok" {
		t.Fatalf("decoded auth = %+v", m)
	}
	// unknown id → empty auth (anonymous pull), not an error
	auth, err = resolver.AuthForRegistry(context.Background(), 99)
	if err != nil || auth != "" {
		t.Fatalf("unknown id auth = %q,%v", auth, err)
	}
}

func TestAuthErrorsNeverLeakSecrets(t *testing.T) {
	c := authCipher(t)
	store := &fakeCredentialStore{fail: errors.New("db boom")}
	resolver := NewAuthResolver(store, c)
	_, err := resolver.AuthForRef(context.Background(), "nginx:latest")
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "password") || strings.Contains(err.Error(), "token") {
		t.Fatalf("error leaked credential: %v", err)
	}
}
