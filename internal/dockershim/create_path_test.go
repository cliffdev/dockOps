package dockershim

import "testing"

// Docker names a container from the ?name= query parameter; the body's
// "Name" field is ignored. Regression: the query param was missing, so every
// wizard deployment produced a random name and ?kw=<draft name> found nothing.
func TestContainerCreatePathIncludesName(t *testing.T) {
	for _, tc := range []struct {
		payload map[string]any
		want    string
	}{
		{map[string]any{"Name": "e2e-box-1"}, "/containers/create?name=e2e-box-1"},
		{map[string]any{"Name": "a b/c"}, "/containers/create?name=a+b%2Fc"},
		{map[string]any{}, "/containers/create"},
		{map[string]any{"Name": ""}, "/containers/create"},
	} {
		if got := containerCreatePath(tc.payload); got != tc.want {
			t.Errorf("containerCreatePath(%v) = %q, want %q", tc.payload, got, tc.want)
		}
	}
}
