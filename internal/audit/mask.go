package audit

import (
	"encoding/json"
	"strings"
)

// sensitiveKeys are matched exactly against the lower-cased JSON key.
// Substring matching (the previous behaviour) masked innocent fields such as
// "keyword", "keys" or "keyboard" while still relying on luck for real
// secrets, so the rule is now explicit (L8).
var sensitiveKeys = map[string]bool{
	"key":           true,
	"password":      true,
	"passwd":        true,
	"pass":          true,
	"pwd":           true,
	"secret":        true,
	"token":         true,
	"auth":          true,
	"authorization": true,
	"credential":    true,
	"credentials":   true,
	"totp":          true,
	"totp_secret":   true,
	"private_key":   true,
	"ssh_key":       true,
	"ssh_secret":    true,
	"apikey":        true,
	"api_key":       true,
}

// sensitiveSuffixes / sensitivePrefixes catch composite names such as
// "api_key", "access_token" or "totp_code" without swallowing plain words.
var sensitiveSuffixes = []string{
	"_key", "-key", "_token", "-token", "_secret", "-secret",
	"_password", "_passwd", "_credential", "_credentials",
}

var sensitivePrefixes = []string{"totp_", "secret_"}

func isSensitiveKey(key string) bool {
	lk := strings.ToLower(key)
	if sensitiveKeys[lk] {
		return true
	}
	for _, s := range sensitiveSuffixes {
		if strings.HasSuffix(lk, s) {
			return true
		}
	}
	for _, p := range sensitivePrefixes {
		if strings.HasPrefix(lk, p) {
			return true
		}
	}
	return false
}

// looksLikePEM reports whether a string carries a private key block. Such a
// value must never reach the audit table, whatever key it arrived under.
func looksLikePEM(v string) bool {
	return strings.Contains(v, "-----BEGIN") && strings.Contains(v, "PRIVATE KEY-----")
}

// MaskParams replaces sensitive values in JSON params with "***".
// Both objects and top-level arrays are supported (batch operations send an
// array body).
func MaskParams(params json.RawMessage) json.RawMessage {
	if len(params) == 0 {
		return params
	}
	var v interface{}
	if err := json.Unmarshal(params, &v); err != nil {
		return params
	}
	switch t := v.(type) {
	case map[string]interface{}:
		maskMap(t)
	case []interface{}:
		maskArray(t)
	default:
		return params // scalars carry no keys to inspect
	}
	out, err := json.Marshal(v)
	if err != nil {
		return params
	}
	return out
}

func maskMap(m map[string]interface{}) {
	for k, v := range m {
		if isSensitiveKey(k) {
			m[k] = "***"
			continue
		}
		switch sub := v.(type) {
		case string:
			if looksLikePEM(sub) {
				m[k] = "***"
			}
		case map[string]interface{}:
			maskMap(sub)
		case []interface{}:
			maskArray(sub)
		}
	}
}

func maskArray(arr []interface{}) {
	for i, v := range arr {
		switch sub := v.(type) {
		case string:
			if looksLikePEM(sub) {
				arr[i] = "***"
			}
		case map[string]interface{}:
			maskMap(sub)
		case []interface{}:
			maskArray(sub)
		}
	}
}
