package api

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/cliffdev/dockops/internal/auth"
)

// T5.1: a confirm token must be single-use — the second call with the
// same token must get 403/4032.
func TestConfirmTokenSingleUse(t *testing.T) {
	confirm := auth.NewConfirmService(5 * time.Minute)
	tok, _ := confirm.Issue(42)

	w1 := httptest.NewRecorder()
	r1 := httptest.NewRequest("DELETE", "/api/v1/nodes/1", nil)
	r1.Header.Set("X-Confirm-Token", tok)
	r1 = r1.WithContext(context.WithValue(r1.Context(), auth.UserContextKey, &auth.Claims{UserID: 42}))
	if !requireConfirm(w1, r1, confirm) {
		t.Error("first requireConfirm should pass")
	}

	w2 := httptest.NewRecorder()
	r2 := httptest.NewRequest("DELETE", "/api/v1/nodes/1", nil)
	r2.Header.Set("X-Confirm-Token", tok)
	r2 = r2.WithContext(context.WithValue(r2.Context(), auth.UserContextKey, &auth.Claims{UserID: 42}))
	if requireConfirm(w2, r2, confirm) {
		t.Error("second requireConfirm with same token should fail")
	}
	if w2.Code != 403 {
		t.Errorf("second call status = %d, want 403", w2.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(w2.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if code, _ := resp["code"].(float64); int(code) != 4032 {
		t.Errorf("second call error code = %v, want 4032", resp["code"])
	}
}

// T5.1: a confirm token must be bound to the issuing user — a token
// issued to user A must not pass for user B.
func TestConfirmTokenBoundToUser(t *testing.T) {
	confirm := auth.NewConfirmService(5 * time.Minute)
	tok, _ := confirm.Issue(42)

	// Simulate user 99 using user 42's token.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("DELETE", "/api/v1/nodes/1", nil)
	r.Header.Set("X-Confirm-Token", tok)
	r = r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, &auth.Claims{UserID: 99}))
	if requireConfirm(w, r, confirm) {
		t.Error("requireConfirm should fail for foreign user token")
	}
	if w.Code != 403 {
		t.Errorf("status = %d, want 403", w.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if code, _ := resp["code"].(float64); int(code) != 4032 {
		t.Errorf("error code = %v, want 4032", resp["code"])
	}
}

// T5.1: missing token, empty token, and zero userID all return 403/4032.
func TestConfirmTokenMissing(t *testing.T) {
	confirm := auth.NewConfirmService(5 * time.Minute)

	cases := []struct {
		name   string
		token  string
		userID int64
	}{
		{"missing header", "", 42},
		{"empty header", "", 42},
		{"zero userID", "sometoken", 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := httptest.NewRecorder()
			r := httptest.NewRequest("DELETE", "/api/v1/nodes/1", nil)
			if c.token != "" {
				r.Header.Set("X-Confirm-Token", c.token)
			}
			if c.userID != 0 {
				r = r.WithContext(context.WithValue(r.Context(), auth.UserContextKey, &auth.Claims{UserID: c.userID}))
			}
			if requireConfirm(w, r, confirm) {
				t.Error("requireConfirm should fail")
			}
			if w.Code != 403 {
				t.Errorf("status = %d, want 403", w.Code)
			}
		})
	}
}
