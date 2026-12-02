package config

import (
	"os"
	"testing"
	"time"
)

func TestLoadDefaults(t *testing.T) {
	t.Setenv("DOCKOPS_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want %q", cfg.HTTPAddr, ":8080")
	}
	if cfg.DBDSN != "postgres://dockops:dockops@localhost:5432/dockops?sslmode=disable" {
		t.Errorf("DBDSN = %q, want default", cfg.DBDSN)
	}
	if cfg.JWTAccessTTL != 15*time.Minute {
		t.Errorf("JWTAccessTTL = %v, want %v", cfg.JWTAccessTTL, 15*time.Minute)
	}
	if cfg.JWTRefreshTTL != 7*24*time.Hour {
		t.Errorf("JWTRefreshTTL = %v, want %v", cfg.JWTRefreshTTL, 7*24*time.Hour)
	}
	if cfg.ConfirmTTL != 5*time.Minute {
		t.Errorf("ConfirmTTL = %v, want %v", cfg.ConfirmTTL, 5*time.Minute)
	}
}

func TestLoadFromEnv(t *testing.T) {
	t.Setenv("DOCKOPS_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("DOCKOPS_HTTP_ADDR", ":9090")
	t.Setenv("DOCKOPS_DB_DSN", "postgres://user:pass@host:5432/db?sslmode=require")
	t.Setenv("DOCKOPS_JWT_ACCESS_TTL", "30m")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.HTTPAddr != ":9090" {
		t.Errorf("HTTPAddr = %q, want %q", cfg.HTTPAddr, ":9090")
	}
	if cfg.DBDSN != "postgres://user:pass@host:5432/db?sslmode=require" {
		t.Errorf("DBDSN = %q", cfg.DBDSN)
	}
	if cfg.JWTAccessTTL != 30*time.Minute {
		t.Errorf("JWTAccessTTL = %v, want %v", cfg.JWTAccessTTL, 30*time.Minute)
	}
}

func TestLoadMasterKeyRequired(t *testing.T) {
	os.Unsetenv("DOCKOPS_MASTER_KEY")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() should error when DOCKOPS_MASTER_KEY is missing")
	}
}

func TestLoadMasterKeyFromEnv(t *testing.T) {
	key := "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"
	t.Setenv("DOCKOPS_MASTER_KEY", key)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.MasterKeyHex != key {
		t.Errorf("MasterKeyHex = %q, want %q", cfg.MasterKeyHex, key)
	}
}

func TestMasterKeyLengthValidation(t *testing.T) {
	t.Setenv("DOCKOPS_MASTER_KEY", "tooshort")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() should error when master key is not 64 hex chars")
	}
}

func TestMasterKeyHexValidation(t *testing.T) {
	// 64 chars but not valid hex (g-z are not hex digits) must be rejected at config load
	t.Setenv("DOCKOPS_MASTER_KEY", "gggggggggggggggggggggggggggggggggggggggggggggggggggggggggggggggg")
	_, err := Load()
	if err == nil {
		t.Fatal("Load() should error when master key is not valid hex")
	}
}

func TestLoadRateLimitDefaults(t *testing.T) {
	t.Setenv("DOCKOPS_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.RateLimitRPS != 100 {
		t.Errorf("RateLimitRPS = %d, want 100", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst != 200 {
		t.Errorf("RateLimitBurst = %d, want 200", cfg.RateLimitBurst)
	}
}

func TestLoadEnvOverrideRateLimit(t *testing.T) {
	t.Setenv("DOCKOPS_MASTER_KEY", "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef")
	t.Setenv("DOCKOPS_RATE_LIMIT_RPS", "50")
	t.Setenv("DOCKOPS_RATE_LIMIT_BURST", "100")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() error: %v", err)
	}
	if cfg.RateLimitRPS != 50 {
		t.Errorf("RateLimitRPS = %d, want 50", cfg.RateLimitRPS)
	}
	if cfg.RateLimitBurst != 100 {
		t.Errorf("RateLimitBurst = %d, want 100", cfg.RateLimitBurst)
	}
}
