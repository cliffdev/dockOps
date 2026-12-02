package role

import "testing"

func TestValidateCode(t *testing.T) {
	cases := []struct {
		in   string
		ok   bool
		want string // normalized output when ok
	}{
		{"Admin", true, "admin"}, // lowercased + trimmed
		{"  ops-engineer  ", true, "ops-engineer"},
		{"dev_ops_1", true, "dev_ops_1"},
		{"a", false, ""},         // too short (min 2)
		{"1abc", false, ""},      // must start with a letter
		{"ab-cd", true, "ab-cd"}, // hyphen allowed mid-code
		{"", false, ""},
		{"toolongrolecodeoverthirtytwocharacters!!", false, ""}, // >32 chars
	}
	for _, c := range cases {
		got, err := ValidateCode(c.in)
		if c.ok && (err != nil || got != c.want) {
			t.Errorf("ValidateCode(%q) = (%q, %v), want (%q, nil)", c.in, got, err, c.want)
		}
		if !c.ok && err == nil {
			t.Errorf("ValidateCode(%q) = %q, want error", c.in, got)
		}
		if !c.ok && err != nil && err != ErrInvalidCode {
			t.Errorf("ValidateCode(%q) error = %v, want ErrInvalidCode", c.in, err)
		}
	}
}
