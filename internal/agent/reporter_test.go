package agent

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// ─── Reporter.Report ─────────────────────────────────────────

func TestReporterReport(t *testing.T) {
	var gotBody []byte
	var gotAuth string
	var gotPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		b, _ := readAll(r.Body)
		gotBody = b
		w.WriteHeader(200)
		w.Write([]byte(`{"status":"ok"}`))
	}))
	defer srv.Close()

	r := NewReporter(srv.URL, 42, "tok123")
	snap := &MetricsSnapshot{Version: AgentVersion, CPU: 35, MemTotal: 8 << 30}

	if err := r.Report(context.Background(), snap); err != nil {
		t.Fatalf("Report() error: %v", err)
	}

	if gotPath != "/api/v1/nodes/42/metrics" {
		t.Errorf("path = %q, want /api/v1/nodes/42/metrics", gotPath)
	}
	if gotAuth != "Bearer tok123" {
		t.Errorf("auth = %q, want Bearer tok123", gotAuth)
	}

	var back MetricsSnapshot
	if err := json.Unmarshal(gotBody, &back); err != nil {
		t.Fatalf("unmarshal body: %v", err)
	}
	if back.CPU != 35 || back.MemTotal != 8<<30 {
		t.Errorf("body mismatch: %+v", back)
	}
}

func TestReporterReportPlatformReject(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(401)
		w.Write([]byte(`{"error":"invalid token"}`))
	}))
	defer srv.Close()

	r := NewReporter(srv.URL, 1, "bad-token")
	snap := &MetricsSnapshot{Version: AgentVersion, CPU: 10, MemTotal: 1 << 30}

	err := r.Report(context.Background(), snap)
	if err == nil {
		t.Fatal("expected error on 401")
	}
}

func TestReporterReportInvalidSnapshot(t *testing.T) {
	r := NewReporter("http://localhost:1", 1, "tok")
	// missing version → Validate fails → Marshal returns error
	snap := &MetricsSnapshot{CPU: 50, MemTotal: 1 << 30}
	err := r.Report(context.Background(), snap)
	if err == nil {
		t.Fatal("invalid snapshot should error")
	}
}

// ─── Capability negotiation ─────────────────────────────────

func TestNegotiate(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]string
		json.NewDecoder(r.Body).Decode(&body)
		if body["version"] != AgentVersion {
			t.Errorf("negotiation frame version = %q, want %q", body["version"], AgentVersion)
		}
		w.Header().Set("Content-Type", "application/json")
		json.NewEncoder(w).Encode(CapabilityResponse{
			Mode: "metrics-only", AgentVersion: "1.0.0",
		})
	}))
	defer srv.Close()

	r := NewReporter(srv.URL, 7, "tok")
	cap, err := r.Negotiate(context.Background())
	if err != nil {
		t.Fatalf("Negotiate() error: %v", err)
	}
	if cap.Mode != "metrics-only" {
		t.Errorf("mode = %q, want metrics-only", cap.Mode)
	}
}

func TestNegotiateServerError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	}))
	defer srv.Close()

	r := NewReporter(srv.URL, 1, "tok")
	_, err := r.Negotiate(context.Background())
	if err == nil {
		t.Fatal("expected error on 500")
	}
}

// ─── helpers ─────────────────────────────────────────────────

func readAll(r interface{ Read(p []byte) (int, error) }) ([]byte, error) {
	buf := make([]byte, 4096)
	n, err := r.Read(buf)
	if err != nil && n == 0 {
		return nil, err
	}
	return buf[:n], nil
}

// ─── HeartbeatLoop (smoke) ───────────────────────────────────

func TestHeartbeatLoopRuns(t *testing.T) {
	count := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		count++
		w.WriteHeader(200)
	}))
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	r := NewReporter(srv.URL, 1, "tok")

	// short interval for test
	go r.HeartbeatLoop(ctx, 50*time.Millisecond, func(_ *CpuSample) (*MetricsSnapshot, *CpuSample, error) {
		return &MetricsSnapshot{Version: AgentVersion, CPU: 10, MemTotal: 1 << 30}, nil, nil
	})

	// let it tick 3 times
	time.Sleep(200 * time.Millisecond)
	cancel()
	time.Sleep(50 * time.Millisecond) // let goroutine exit

	if count < 2 {
		t.Errorf("expected at least 2 reports, got %d", count)
	}
	if count > 10 {
		t.Errorf("too many reports: %d (interval too short?)", count)
	}
}
