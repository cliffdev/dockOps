package api

import (
	"net/http"

	"github.com/cliffdev/dockops/internal/auth"
)

// requireConfirm validates the X-Confirm-Token header against the current
// user. On failure it writes 403/4032 and returns false; the handler must
// abort immediately. On success the token is consumed (one-time use).
//
// T5.1 / R-RES-02: all delete-class operations route through this helper.
// The legacy 4034 code is deprecated; every caller now uses 4032.
func requireConfirm(w http.ResponseWriter, r *http.Request, confirm *auth.ConfirmService) bool {
	tok := r.Header.Get("X-Confirm-Token")
	uid := userIDFrom(r)
	if tok == "" || uid == 0 || !confirm.Verify(tok, uid) {
		writeErr(w, 403, 4032, "confirmation token required")
		return false
	}
	return true
}
