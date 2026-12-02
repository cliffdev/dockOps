package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"time"
)

// Reporter sends MetricsSnapshot to the platform API.
type Reporter struct {
	PlatformURL string // e.g. "https://dockops.internal"
	NodeID      int64
	Token       string // Bearer token from /etc/dockops-agent/token
	Client      *http.Client
}

// NewReporter creates a reporter.
func NewReporter(platformURL string, nodeID int64, token string) *Reporter {
	return &Reporter{
		PlatformURL: platformURL,
		NodeID:      nodeID,
		Token:       token,
		Client:      &http.Client{Timeout: 10 * time.Second},
	}
}

// Report sends one MetricsSnapshot to POST /api/v1/nodes/{id}/metrics.
// Returns error on non-2xx or network failure.
func (r *Reporter) Report(ctx context.Context, snap *MetricsSnapshot) error {
	body, err := snap.Marshal()
	if err != nil {
		return fmt.Errorf("marshal snapshot: %w", err)
	}

	url := fmt.Sprintf("%s/api/v1/nodes/%d/metrics", r.PlatformURL, r.NodeID)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Token)

	resp, err := r.Client.Do(req)
	if err != nil {
		return fmt.Errorf("send report: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("platform rejected report: HTTP %d: %s", resp.StatusCode, string(raw))
	}
	return nil
}

// HeartbeatLoop collects and reports every interval until ctx is cancelled.
// On collection error it retries on the next tick (the platform holds the
// last good sample in its ring buffer).
func (r *Reporter) HeartbeatLoop(ctx context.Context, interval time.Duration, collect func(*CpuSample) (*MetricsSnapshot, *CpuSample, error)) {
	var prevCPU *CpuSample
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			snap, prev, err := collect(prevCPU)
			if err != nil {
				continue // skip this tick; next tick retries
			}
			prevCPU = prev
			if err := r.Report(ctx, snap); err != nil {
				log.Printf("report failed: %v", err)
			}
		}
	}
}

// ParseResponse decodes a platform capability response (version negotiation).
type CapabilityResponse struct {
	Mode         string `json:"mode"`          // metrics-only | metrics+sshfwd
	AgentVersion string `json:"agent_version"` // platform's expected agent version
}

// Negotiate sends the first frame (version) and reads the platform's capability.
func (r *Reporter) Negotiate(ctx context.Context) (*CapabilityResponse, error) {
	frame := map[string]string{"version": AgentVersion}
	body, _ := json.Marshal(frame)

	url := fmt.Sprintf("%s/api/v1/nodes/%d/capabilities", r.PlatformURL, r.NodeID)
	req, err := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+r.Token)

	resp, err := r.Client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("negotiate: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		raw, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("capability negotiation failed: HTTP %d: %s", resp.StatusCode, string(raw))
	}

	var cap CapabilityResponse
	if err := json.NewDecoder(resp.Body).Decode(&cap); err != nil {
		return nil, fmt.Errorf("decode capability: %w", err)
	}
	return &cap, nil
}
