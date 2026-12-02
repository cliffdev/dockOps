package api

import (
	"testing"

	"github.com/cliffdev/dockops/internal/auth"
	"github.com/cliffdev/dockops/internal/rbac"
)

// L7: 403/4003 meant "no permission" in RBAC but was also returned for a
// wrong 2FA code, so the frontend could not tell "you may not do this" from
// "your code was wrong". 2FA failures now carry their own code (4006).
func TestErrToStatusSeparates2FAFromForbidden(t *testing.T) {
	if st, code := errToStatus(rbac.ErrForbidden); st != 403 || code != 4003 {
		t.Errorf("rbac forbidden = %d/%d, want 403/4003", st, code)
	}
	if st, code := errToStatus(auth.ErrInvalid2FA); st != 401 || code != 4006 {
		t.Errorf("invalid 2FA = %d/%d, want 401/4006", st, code)
	}
	if st, code := errToStatus2FA(auth.ErrInvalidEnrollment); st != 400 || code != 4006 {
		t.Errorf("invalid enrollment = %d/%d, want 400/4006", st, code)
	}
	if st, code := errToStatus2FA(auth.ErrTOTPNotEnabled); st != 400 || code != 4006 {
		t.Errorf("2FA not enabled = %d/%d, want 400/4006", st, code)
	}
}
