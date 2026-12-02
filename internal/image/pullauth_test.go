package image

import (
	"context"
	"errors"
	"testing"
)

// authGateway records the registry auth it received on pull.
type authGateway struct {
	fakeGateway
	lastAuth string
}

func (g *authGateway) ImagePull(ctx context.Context, nodeID int64, ref, registryAuth string, emit func(map[string]any)) error {
	g.lastAuth = registryAuth
	return g.fakeGateway.ImagePull(ctx, nodeID, ref, registryAuth, emit)
}

// authResolver stub implements image.RegistryAuthResolver.
type authResolver struct {
	byRef string
	byID  map[int64]string
	err   error
}

func (r *authResolver) AuthForRef(ctx context.Context, ref string) (string, error) {
	return r.byRef, r.err
}
func (r *authResolver) AuthForRegistry(ctx context.Context, id int64) (string, error) {
	if v, ok := r.byID[id]; ok {
		return v, r.err
	}
	return "", r.err
}

func TestPullPassesResolvedAuthToGateway(t *testing.T) {
	gw := &authGateway{}
	svc := NewService(gw, func() []int64 { return []int64{1} })
	svc.SetAuthResolver(&authResolver{byRef: "auth-for-ref"})

	if err := svc.Pull(context.Background(), 1, "private.example.com/app:v1", func(PullResult) {}); err != nil {
		t.Fatal(err)
	}
	if gw.lastAuth != "auth-for-ref" {
		t.Fatalf("gateway auth = %q, want auth-for-ref", gw.lastAuth)
	}
}

func TestPullWithRegistryUsesExplicitCredential(t *testing.T) {
	gw := &authGateway{}
	svc := NewService(gw, func() []int64 { return []int64{1} })
	svc.SetAuthResolver(&authResolver{byRef: "ref-auth", byID: map[int64]string{7: "id-auth"}})

	if err := svc.PullWithRegistry(context.Background(), 1, "app:v1", 7, func(PullResult) {}); err != nil {
		t.Fatal(err)
	}
	if gw.lastAuth != "id-auth" {
		t.Fatalf("gateway auth = %q, want id-auth", gw.lastAuth)
	}
}

func TestPullAuthResolverFailureDoesNotBlockPull(t *testing.T) {
	gw := &authGateway{}
	svc := NewService(gw, func() []int64 { return []int64{1} })
	svc.SetAuthResolver(&authResolver{err: errors.New("lookup failed")})

	// Credential availability must not prevent a pull; it degrades to anonymous.
	if err := svc.Pull(context.Background(), 1, "nginx:latest", func(PullResult) {}); err != nil {
		t.Fatalf("pull should degrade to anonymous, got %v", err)
	}
	if gw.lastAuth != "" {
		t.Fatalf("gateway auth = %q, want empty on resolver failure", gw.lastAuth)
	}
}
