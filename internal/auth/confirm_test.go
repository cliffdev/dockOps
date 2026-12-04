package auth

import (
	"testing"
	"time"
)

func TestConfirmIssueAndVerify(t *testing.T) {
	svc := NewConfirmService(5 * time.Minute)
	tok, err := svc.Issue(42)
	if err != nil {
		t.Fatalf("Issue() error: %v", err)
	}
	if !svc.Verify(tok, 42) {
		t.Error("Verify() should return true for valid token")
	}
}

func TestConfirmOneTimeUse(t *testing.T) {
	svc := NewConfirmService(5 * time.Minute)
	tok, _ := svc.Issue(42)
	if !svc.Verify(tok, 42) {
		t.Error("first Verify should succeed")
	}
	if svc.Verify(tok, 42) {
		t.Error("second Verify should fail — token is one-time use")
	}
}

func TestConfirmWrongUser(t *testing.T) {
	svc := NewConfirmService(5 * time.Minute)
	tok, _ := svc.Issue(42)
	if svc.Verify(tok, 99) {
		t.Error("Verify() should fail for wrong user ID")
	}
}

func TestConfirmExpired(t *testing.T) {
	svc := NewConfirmService(1 * time.Millisecond)
	tok, _ := svc.Issue(42)
	time.Sleep(2 * time.Millisecond)
	if svc.Verify(tok, 42) {
		t.Error("Verify() should fail for expired token")
	}
}

func TestConfirmUnknownToken(t *testing.T) {
	svc := NewConfirmService(5 * time.Minute)
	if svc.Verify("nonexistent", 42) {
		t.Error("Verify() should fail for unknown token")
	}
}

func TestSessionRevokeAccess(t *testing.T) {
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	store := NewSessionStore(NewRefreshStore(mgr))

	tok, _ := mgr.IssueAccessToken(1, "u", "r")
	claims, _ := mgr.Verify(tok)
	if store.IsRevoked(claims.ID) {
		t.Error("token should not be revoked initially")
	}
	store.RevokeAccess(claims.ID, claims.ExpiresAt.Time)
	if !store.IsRevoked(claims.ID) {
		t.Error("token should be revoked after RevokeAccess")
	}
}

func TestSessionLogout(t *testing.T) {
	mgr := NewJWTManager([]byte("test-secret-test-secret-test-secret"), 15*time.Minute, 7*24*time.Hour)
	refreshStore := NewRefreshStore(mgr)
	store := NewSessionStore(refreshStore)

	access, _ := mgr.IssueAccessToken(1, "u", "r")
	refresh, _ := mgr.IssueRefreshToken(1, "u", "r")
	refreshStore.Save(refresh, 1)

	store.Logout(access, refresh, mgr)

	accessClaims, _ := mgr.Verify(access)
	if !store.IsRevoked(accessClaims.ID) {
		t.Error("access token should be revoked after logout")
	}

	refreshClaims, _ := mgr.Verify(refresh)
	if refreshStore.IsValid(refreshClaims.ID) {
		t.Error("refresh token should be revoked after logout")
	}
}
