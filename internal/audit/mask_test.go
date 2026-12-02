package audit

import (
	"encoding/json"
	"testing"
)

func TestMaskPassword(t *testing.T) {
	input := json.RawMessage(`{"username":"admin","password":"secret123"}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	if m["password"] != "***" {
		t.Errorf("password not masked: got %v", m["password"])
	}
	if m["username"] != "admin" {
		t.Errorf("username should not be masked: got %v", m["username"])
	}
}

func TestMaskToken(t *testing.T) {
	input := json.RawMessage(`{"token":"ghp_xxxxxxxxxxxx","data":"normal"}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	if m["token"] != "***" {
		t.Errorf("token not masked: got %v", m["token"])
	}
}

func TestMaskSecret(t *testing.T) {
	input := json.RawMessage(`{"api_key":"sk-xxx","secret":"shh","name":"hello"}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	if m["api_key"] != "***" {
		t.Errorf("api_key not masked")
	}
	if m["secret"] != "***" {
		t.Errorf("secret not masked")
	}
	if m["name"] != "hello" {
		t.Errorf("name should not be masked")
	}
}

func TestMaskNested(t *testing.T) {
	input := json.RawMessage(`{"node":{"host":"1.2.3.4","password":"abc","port":22}}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	node := m["node"].(map[string]interface{})
	if node["password"] != "***" {
		t.Errorf("nested password not masked: got %v", node["password"])
	}
	if node["host"] != "1.2.3.4" {
		t.Errorf("nested host should not be masked")
	}
}

func TestMaskEmptyParams(t *testing.T) {
	out := MaskParams(nil)
	if string(out) != "null" && string(out) != "" {
		t.Errorf("nil input should return nil, got %s", out)
	}
}

func TestMaskNonJSON(t *testing.T) {
	input := json.RawMessage(`not-json`)
	out := MaskParams(input)
	if string(out) != `not-json` {
		t.Errorf("non-JSON should pass through unchanged")
	}
}

func TestMaskSSHPrivateKeyBlock(t *testing.T) {
	input := json.RawMessage(`{"private_key":"-----BEGIN OPENSSH PRIVATE KEY-----\nb3BlbnNzaC1rZXktdjEAAAAACm9wZW5zc2gtdjEAAAAA\ndXNlcm5hbWU=\n-----END OPENSSH PRIVATE KEY-----"}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	if m["private_key"] != "***" {
		t.Errorf("SSH private key should be masked")
	}
}

func TestMaskArray(t *testing.T) {
	input := json.RawMessage(`{"items":[{"name":"a","password":"x1"},{"name":"b","password":"x2"}]}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	items := m["items"].([]interface{})
	for i, item := range items {
		im := item.(map[string]interface{})
		if im["password"] != "***" {
			t.Errorf("item %d password not masked", i)
		}
	}
}

// L8: "key" used to be matched as a substring, so an innocent
// {"keyword":"nginx"} was masked while real secrets in
// {"api_key": ...} relied on the same loose match.
func TestMaskKeyMatchingIsPrecise(t *testing.T) {
	cases := []struct {
		name    string
		input   string
		masked  bool
		keyName string
	}{
		{"exact key", `{"key":"a1b2c3"}`, true, "key"},
		{"api_key suffix", `{"api_key":"sk-1"}`, true, "api_key"},
		{"private key suffix", `{"ssh_private_key":"x"}`, true, "ssh_private_key"},
		{"keyword untouched", `{"keyword":"nginx"}`, false, "keyword"},
		{"keys untouched", `{"keys":"a,b"}`, false, "keys"},
		{"keyboard untouched", `{"keyboard":"us"}`, false, "keyboard"},
		{"token suffix", `{"access_token":"t"}`, true, "access_token"},
		{"totp prefix", `{"totp_code":"123456"}`, true, "totp_code"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := MaskParams(json.RawMessage(tc.input))
			var m map[string]interface{}
			if err := json.Unmarshal(out, &m); err != nil {
				t.Fatalf("unmarshal: %v", err)
			}
			masked := m[tc.keyName] == "***"
			if masked != tc.masked {
				t.Errorf("%s masked = %v, want %v (value %v)", tc.keyName, masked, tc.masked, m[tc.keyName])
			}
		})
	}
}

// L8: audit params can be a top-level JSON array (batch operations). The old
// implementation only unmarshalled into a map, so arrays were stored unmasked.
func TestMaskTopLevelArray(t *testing.T) {
	input := json.RawMessage(`[{"name":"a","password":"p1"},{"name":"b","token":"t2"}]`)
	out := MaskParams(input)

	var arr []map[string]interface{}
	if err := json.Unmarshal(out, &arr); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if len(arr) != 2 {
		t.Fatalf("len = %d, want 2", len(arr))
	}
	if arr[0]["password"] != "***" {
		t.Errorf("array item 0 password = %v, want ***", arr[0]["password"])
	}
	if arr[1]["token"] != "***" {
		t.Errorf("array item 1 token = %v, want ***", arr[1]["token"])
	}
	if arr[0]["name"] != "a" {
		t.Errorf("array item 0 name = %v, want a", arr[0]["name"])
	}
}

// A PEM block must be masked even when it arrives under an unexpected key.
func TestMaskPEMValueUnderUnknownKey(t *testing.T) {
	input := json.RawMessage(`{"data":"-----BEGIN OPENSSH PRIVATE KEY-----\nAAAA\n-----END OPENSSH PRIVATE KEY-----"}`)
	out := MaskParams(input)
	var m map[string]interface{}
	json.Unmarshal(out, &m)
	if m["data"] != "***" {
		t.Errorf("PEM value should be masked, got %v", m["data"])
	}
}
