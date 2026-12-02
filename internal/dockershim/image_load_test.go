package dockershim

import "testing"

// Docker /images/load streams errors as JSON lines with HTTP 200. Ignoring
// them reported a bogus 201 for non-tar uploads.
func TestExtractLoadError(t *testing.T) {
	bad := []byte("{\"errorDetail\":{\"message\":\"invalid tar header\"},\"error\":\"invalid tar header\"}\n")
	if got := extractLoadError(bad); got != "invalid tar header" {
		t.Errorf("extractLoadError(bad) = %q, want invalid tar header", got)
	}
	ok := []byte("{\"stream\":\"Loaded image: alpine:3.21\"}\n")
	if got := extractLoadError(ok); got != "" {
		t.Errorf("extractLoadError(ok) = %q, want empty", got)
	}
}
