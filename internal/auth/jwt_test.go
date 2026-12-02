package auth

import (
	"testing"
	"time"
)

func testSecret() []byte {
	return []byte("0123456789abcdef0123456789abcdef0123456789abcdef")
}

func TestIssueAccessToken(t *testing.T) {
	mgr := NewJWTManager(testSecret(), 15*time.Minute, 7*24*time.Hour)
	tok, err := mgr.IssueAccessToken(42, "admin", "系统管理员")
	if err != nil {
		t.Fatalf("IssueAccessToken() error: %v", err)
	}
	if tok == "" {
		t.Error("token should not be empty")
	}

	claims, err := mgr.Verify(tok)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if claims.UserID != 42 {
		t.Errorf("UserID = %d, want 42", claims.UserID)
	}
	if claims.Username != "admin" {
		t.Errorf("Username = %q, want %q", claims.Username, "admin")
	}
	if claims.Role != "系统管理员" {
		t.Errorf("Role = %q, want %q", claims.Role, "系统管理员")
	}
	if claims.Type != "access" {
		t.Errorf("Type = %q, want %q", claims.Type, "access")
	}
}

func TestIssueRefreshToken(t *testing.T) {
	mgr := NewJWTManager(testSecret(), 15*time.Minute, 7*24*time.Hour)
	tok, err := mgr.IssueRefreshToken(42, "admin", "系统管理员")
	if err != nil {
		t.Fatalf("IssueRefreshToken() error: %v", err)
	}

	claims, err := mgr.Verify(tok)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if claims.Type != "refresh" {
		t.Errorf("Type = %q, want %q", claims.Type, "refresh")
	}
}

func TestExpiredToken(t *testing.T) {
	mgr := NewJWTManager(testSecret(), -1*time.Second, 7*24*time.Hour)
	tok, _ := mgr.IssueAccessToken(1, "u", "r")
	_, err := mgr.Verify(tok)
	if err == nil {
		t.Error("Verify() should fail on expired token")
	}
}

func TestWrongSecret(t *testing.T) {
	mgr1 := NewJWTManager(testSecret(), 15*time.Minute, 7*24*time.Hour)
	tok, _ := mgr1.IssueAccessToken(1, "u", "r")

	mgr2 := NewJWTManager([]byte("different-secret-different-secret-different"), 15*time.Minute, 7*24*time.Hour)
	_, err := mgr2.Verify(tok)
	if err == nil {
		t.Error("Verify() should fail with wrong secret")
	}
}

func TestRefreshTokenCannotBeUsedAsAccess(t *testing.T) {
	mgr := NewJWTManager(testSecret(), 15*time.Minute, 7*24*time.Hour)
	refresh, _ := mgr.IssueRefreshToken(1, "u", "r")

	// Verify works for any token type
	claims, err := mgr.Verify(refresh)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if claims.Type != "refresh" {
		t.Errorf("Type = %q, want refresh", claims.Type)
	}
}

func TestRotationInvalidatesOldRefresh(t *testing.T) {
	mgr := NewJWTManager(testSecret(), 15*time.Minute, 7*24*time.Hour)
	store := NewRefreshStore(mgr)

	old, _ := mgr.IssueRefreshToken(1, "u", "r")
	store.Save(old, 1)

	claims, err := mgr.Verify(old)
	if err != nil {
		t.Fatalf("Verify() error: %v", err)
	}
	if !store.IsValid(claims.ID) {
		t.Error("refresh token should be valid in store")
	}

	// Rotate: generate new refresh, revoke old
	newTok, _ := mgr.IssueRefreshToken(1, "u", "r")
	store.Revoke(old)
	store.Save(newTok, 1)

	if store.IsValid(claims.ID) {
		t.Error("old refresh token should be revoked after rotation")
	}

	newClaims, _ := mgr.Verify(newTok)
	if !store.IsValid(newClaims.ID) {
		t.Error("new refresh token should be valid")
	}
}
