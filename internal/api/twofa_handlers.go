package api

import (
	"errors"
	"net/http"

	"github.com/cliffdev/dockops/internal/auth"
)

// twofaUnavailable guards against a missing service (tests / partial wiring).
func twofaUnavailable(w http.ResponseWriter, svc *auth.TOTPService) bool {
	if svc == nil {
		writeErr(w, 501, 5001, "2FA service unavailable")
		return true
	}
	return false
}

func twofaStatusHandler(svc *auth.TOTPService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if twofaUnavailable(w, svc) {
			return
		}
		enabled, err := svc.Status(r.Context(), userIDFrom(r))
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"enabled": enabled})
	}
}

func twofaEnrollHandler(svc *auth.TOTPService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if twofaUnavailable(w, svc) {
			return
		}
		var body struct {
			Account string `json:"account"`
		}
		_ = decodeJSON(w, r, &body)
		account := body.Account
		if account == "" {
			account = "user"
		}
		enrollment, err := svc.Enroll(r.Context(), userIDFrom(r), account)
		if err != nil {
			writeDomainErr(w, err)
			return
		}
		// The secret is intentionally returned exactly once, in the response:
		// request-body audit capture and logs never see it (L8/L14).
		writeJSON(w, 200, enrollment)
	}
}

func twofaConfirmHandler(svc *auth.TOTPService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if twofaUnavailable(w, svc) {
			return
		}
		var body struct {
			EnrollmentID string `json:"enrollment_id"`
			Code         string `json:"code"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if err := svc.Confirm(r.Context(), userIDFrom(r), body.EnrollmentID, body.Code); err != nil {
			st, code := errToStatus2FA(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"enabled": true})
	}
}

func twofaDisableHandler(svc *auth.TOTPService) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if twofaUnavailable(w, svc) {
			return
		}
		var body struct {
			Code string `json:"code"`
		}
		if !decodeJSON(w, r, &body) {
			return
		}
		if err := svc.Disable(r.Context(), userIDFrom(r), body.Code); err != nil {
			st, code := errToStatus2FA(err)
			writeErr(w, st, code, err.Error())
			return
		}
		writeJSON(w, 200, map[string]any{"enabled": false})
	}
}

func errToStatus2FA(err error) (int, int) {
	switch {
	case errors.Is(err, auth.ErrInvalidEnrollment), errors.Is(err, auth.ErrInvalid2FA),
		errors.Is(err, auth.ErrTOTPNotEnabled):
		// L7: 2FA failures use 4006 so the UI can distinguish them from
		// RBAC 403/4003 ("no permission").
		return 400, 4006
	default:
		return errToStatus(err)
	}
}
