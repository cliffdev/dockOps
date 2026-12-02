package api

import (
	"encoding/json"
	"errors"
	"net/http"
)

// bodyLimit wraps the request body in an http.MaxBytesReader so that handlers
// reading the body past the limit receive a *http.MaxBytesError from Read.
func bodyLimit(max int64) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, max)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// decodeJSON decodes a JSON request body into v. It reports whether decoding
// succeeded; on failure it writes the appropriate error response:
//   - 413/4009 when the body exceeds the route's MaxBytesReader limit,
//   - 400/4000 for malformed/empty JSON.
//
// Handlers should use this helper instead of json.NewDecoder(r.Body).Decode
// so that body-limit violations are uniformly mapped to 413/4009.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeErr(w, http.StatusRequestEntityTooLarge, 4009, "request body too large")
			return false
		}
		writeErr(w, http.StatusBadRequest, 4000, "invalid request body")
		return false
	}
	return true
}
