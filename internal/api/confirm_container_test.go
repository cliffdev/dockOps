package api

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/cliffdev/dockops/internal/container"
)

// T5.2: DELETE /containers/{nodeId}/{id} without X-Confirm-Token must
// return 403/4032, not proceed to the gateway.
func TestDeleteRequiresConfirmToken(t *testing.T) {
	deps := testDeps()
	deps.ContainerSvc = container.NewService(&minGateway{envs: map[int64]string{1: "prod"}}, nil, nil)
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "ops", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("DELETE", "/api/v1/containers/1/aaa", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 403 {
		t.Errorf("status = %d, want 403 (confirm token required)", rec.Code)
	}
	var resp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if code, _ := resp["code"].(float64); int(code) != 4032 {
		t.Errorf("error code = %v, want 4032", resp["code"])
	}
}

// T5.2: POST /containers/{nodeId}/{id}/remove without X-Confirm-Token must
// return 403/4032 — action=remove is a delete-class operation.
func TestContainerActionRemoveRequiresConfirmToken(t *testing.T) {
	deps := testDeps()
	deps.ContainerSvc = container.NewService(&minGateway{envs: map[int64]string{1: "prod"}}, nil, nil)
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "ops", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("POST", "/api/v1/containers/1/aaa/remove", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 403 {
		t.Errorf("status = %d, want 403 (confirm token required for remove)", rec.Code)
	}
}

// T5.2: batch delete requires a per-item confirm_token. Items with valid
// token succeed; items with missing/invalid token get ok=false without a
// blanket 403. A single token is single-use: reusing it for a second item
// must fail that item.
func TestBatchDeleteIssuesTokenPerItem(t *testing.T) {
	deps := testDeps()
	deps.ContainerSvc = container.NewService(&minGateway{envs: map[int64]string{1: "prod"}}, nil, nil)
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "ops", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}

	tok1, _ := deps.Confirm.Issue(1)
	tok2, _ := deps.Confirm.Issue(1)

	body, _ := json.Marshal(map[string]any{
		"ids": []map[string]any{
			{"node_id": 1, "id": "aaa", "confirm_token": tok1},
			{"node_id": 1, "id": "bbb", "confirm_token": tok2},
			{"node_id": 1, "id": "ccc", "confirm_token": ""},
		},
		"action": "remove",
	})
	req := httptest.NewRequest("POST", "/api/v1/containers/batch", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("batch status = %d, want 200 (per-item results, not blanket 403)", rec.Code)
	}
	var resp struct {
		Results []container.BatchResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("results len = %d, want 3", len(resp.Results))
	}
	if !resp.Results[0].OK {
		t.Errorf("item aaa: valid token should succeed, got err=%q", resp.Results[0].Err)
	}
	if !resp.Results[1].OK {
		t.Errorf("item bbb: valid token should succeed, got err=%q", resp.Results[1].Err)
	}
	if resp.Results[2].OK {
		t.Error("item ccc: missing token must fail (ok=false)")
	}
}

// T5.2: a confirm token is single-use — reusing the same token for two
// batch items must fail the second item.
func TestBatchDeleteTokenSingleUsePerItem(t *testing.T) {
	deps := testDeps()
	deps.ContainerSvc = container.NewService(&minGateway{envs: map[int64]string{1: "prod"}}, nil, nil)
	router := NewRouter(deps)

	token, err := deps.JWT.IssueAccessToken(1, "ops", "运维工程师")
	if err != nil {
		t.Fatal(err)
	}

	tok, _ := deps.Confirm.Issue(1)

	body, _ := json.Marshal(map[string]any{
		"ids": []map[string]any{
			{"node_id": 1, "id": "aaa", "confirm_token": tok},
			{"node_id": 1, "id": "bbb", "confirm_token": tok},
		},
		"action": "remove",
	})
	req := httptest.NewRequest("POST", "/api/v1/containers/batch", bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != 200 {
		t.Fatalf("batch status = %d, want 200", rec.Code)
	}
	var resp struct {
		Results []container.BatchResult `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if !resp.Results[0].OK {
		t.Errorf("item aaa: first use of token should succeed, got err=%q", resp.Results[0].Err)
	}
	if resp.Results[1].OK {
		t.Error("item bbb: second use of same token must fail (single-use)")
	}
}
