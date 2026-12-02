package image

import (
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/rbac"
)

// ImageRow is an API-facing image summary.
type ImageRow struct {
	ID     string `json:"id"`
	Repo   string `json:"repo"`
	Tag    string `json:"tag"`
	Ref    string `json:"ref"`
	Digest string `json:"digest"`
	NodeID int64  `json:"node_id"`
	Node   string `json:"node"`
	Env    string `json:"env"`
	SizeMB int64  `json:"size_mb"`
	// CreatedAt 是镜像构建时间（docker /images/json 的 Created），RFC3339。
	CreatedAt string `json:"created_at,omitempty"`
	// Referenced 是该 ref 在多少个节点上存在（M30：此前 UI 误标为“容器引用数”）。
	Referenced int `json:"referenced"`
}

// Gateway is the subset of dockershim the image service needs.
type Gateway interface {
	NodeName(ctx context.Context, nodeID int64) string
	NodeEnv(ctx context.Context, nodeID int64) string
	ImageList(ctx context.Context, nodeID int64) ([]RawImage, error)
	ImagePull(ctx context.Context, nodeID int64, ref, registryAuth string, emit func(progress map[string]any)) error
	ImageLoad(ctx context.Context, nodeID int64, tar io.Reader, tag string) (string, error)
	ImageRemove(ctx context.Context, nodeID int64, ref string) error
}

// RawImage is the SDK image entry (decoupled so tests stay SDK-free).
type RawImage struct {
	ID       string
	RepoTags []string
	Digest   string
	Size     int64
	// Created is the image build time (unix seconds, 0 = unknown).
	Created int64
}

// RegistryAuthResolver supplies Docker registry auth for a pull. The registry
// package implements it; image stays decoupled from DB/crypto.
type RegistryAuthResolver interface {
	AuthForRef(ctx context.Context, ref string) (string, error)
	AuthForRegistry(ctx context.Context, id int64) (string, error)
}

// Service is the image domain service.
type Service struct {
	gateway Gateway
	nodes   func() []int64
	auth    RegistryAuthResolver
}

// NewService wires deps.
func NewService(gateway Gateway, nodes func() []int64) *Service {
	return &Service{gateway: gateway, nodes: nodes}
}

// SetAuthResolver injects registry credential resolution (9.4). Without it
// pulls are anonymous, preserving prior behaviour.
func (s *Service) SetAuthResolver(resolver RegistryAuthResolver) { s.auth = resolver }

// List fans out to each node, aggregates, and annotates reference counts.
func (s *Service) List(ctx context.Context) ([]ImageRow, error) {
	if s.nodes == nil {
		return []ImageRow{}, nil
	}
	type res struct {
		id   int64
		rows []RawImage
		err  error
	}
	ch := make(chan res, 16)
	var wg sync.WaitGroup
	for _, id := range s.nodes() {
		wg.Add(1)
		go func(id int64) {
			defer wg.Done()
			rows, err := s.gateway.ImageList(ctx, id)
			ch <- res{id: id, rows: rows, err: err}
		}(id)
	}
	wg.Wait()
	close(ch)

	// count references: ref → count
	refCount := map[string]int{}
	out := make([]ImageRow, 0)
	for r := range ch {
		if r.err != nil {
			continue
		}
		for _, raw := range r.rows {
			row := ImageRow{
				ID:        raw.ID,
				Digest:    raw.Digest,
				SizeMB:    raw.Size / (1024 * 1024),
				CreatedAt: unixRFC3339(raw.Created),
				NodeID:    r.id,
				Node:      s.gateway.NodeName(ctx, r.id),
				Env:       s.gateway.NodeEnv(ctx, r.id),
			}
			if !rbac.EnvAllowed(rbac.EnvScope(ctx), row.Env) {
				continue
			}
			if len(raw.RepoTags) > 0 {
				for _, t := range raw.RepoTags {
					refCount[t]++
				}
				row.Repo, row.Tag = splitTag(raw.RepoTags[0])
				row.Ref = raw.RepoTags[0]
			} else {
				row.Ref = "<none>"
				row.Tag = "<none>"
			}
			out = append(out, row)
		}
	}
	for i := range out {
		out[i].Referenced = refCount[out[i].Ref]
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Ref < out[j].Ref })
	return out, nil
}

// splitTag splits "repo:tag" into repo and tag (no tag → "<latest>").
func splitTag(ref string) (repo, tag string) {
	if i := strings.LastIndex(ref, ":"); i > 0 && !strings.Contains(ref[i:], "/") {
		return ref[:i], ref[i+1:]
	}
	return ref, ""
}

// unixRFC3339 renders a docker unix-seconds timestamp; 0 means unknown and
// yields an empty string (the UI shows "—" instead of the 1970 epoch).
func unixRFC3339(sec int64) string {
	if sec <= 0 {
		return ""
	}
	return time.Unix(sec, 0).UTC().Format(time.RFC3339)
}

// PullResult is the progress frame emitted during a pull.
type PullResult struct {
	Stage    string  `json:"stage"`    // Pulling | Downloading | Verifying | Complete | Error
	Progress float64 `json:"progress"` // 0..100
	Layer    string  `json:"layer,omitempty"`
	Message  string  `json:"message,omitempty"`
	// Detail 保留 Docker 原始 status 文本（M21），UI 阶段条用 Stage，
	// 明细列表用 Detail，两者互不干扰。
	Detail string `json:"detail,omitempty"`
}

// assertNodeEnv rejects cross-environment operations (H17).
func (s *Service) assertNodeEnv(ctx context.Context, nodeID int64) error {
	scope := rbac.EnvScope(ctx)
	if scope == "" || s.gateway == nil {
		return nil
	}
	if env := s.gateway.NodeEnv(ctx, nodeID); !rbac.EnvAllowed(scope, env) {
		return fmt.Errorf("%w: node %d is %s", rbac.ErrEnvIsolated, nodeID, env)
	}
	return nil
}

// Pull pulls an image on one node with progress callback. Credentials are
// resolved from the ref's registry host when available; lookup failures
// degrade to anonymous pulls so registry lookup never blocks a pull.
func (s *Service) Pull(ctx context.Context, nodeID int64, ref string, onFrame func(PullResult)) error {
	return s.PullWithRegistry(ctx, nodeID, ref, 0, onFrame)
}

// PullWithRegistry pulls using an explicitly selected registry's credentials
// when registryID > 0; otherwise it resolves by the ref's registry host.
func (s *Service) PullWithRegistry(ctx context.Context, nodeID int64, ref string, registryID int64, onFrame func(PullResult)) error {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	registryAuth := ""
	if s.auth != nil {
		var err error
		if registryID > 0 {
			registryAuth, err = s.auth.AuthForRegistry(ctx, registryID)
		} else {
			registryAuth, err = s.auth.AuthForRef(ctx, ref)
		}
		// Auth lookup failures are non-fatal: the node may still pull
		// anonymously (public image / already-cached layer).
		if err != nil {
			registryAuth = ""
		}
	}
	return s.gateway.ImagePull(ctx, nodeID, ref, registryAuth, func(progress map[string]any) {
		onFrame(frameFrom(progress))
	})
}

// frameFrom maps a docker progress JSON line to PullResult.
func frameFrom(p map[string]any) PullResult {
	r := PullResult{}
	raw := ""
	if v, ok := p["status"].(string); ok {
		raw = v
	}
	r.Detail = raw
	r.Stage = normalizeStage(raw)
	if v, ok := p["progressDetail"].(map[string]any); ok {
		if cur, ok := v["current"].(float64); ok {
			if tot, ok := v["total"].(float64); ok && tot > 0 {
				r.Progress = cur / tot * 100
			}
		}
	}
	if v, ok := p["id"].(string); ok {
		r.Layer = v
	}
	if v, ok := p["error"].(string); ok {
		r.Message = v
		r.Stage = "Error"
	}
	return r
}

// normalizeStage 把 Docker 的自由文本 status 归一化为 UI 认识的四个阶段（M21）。
// 未知文本返回空串，不误点亮阶段条。
func normalizeStage(status string) string {
	s := strings.ToLower(status)
	switch {
	case s == "":
		return ""
	case strings.Contains(s, "error") || strings.Contains(s, "failed"):
		return "Error"
	case strings.Contains(s, "downloading"):
		return "Downloading"
	case strings.Contains(s, "status: downloaded"),
		strings.Contains(s, "status: image is up to date"),
		strings.HasPrefix(s, "digest:"):
		return "Complete"
	case strings.Contains(s, "extracting"),
		strings.Contains(s, "verifying"),
		strings.Contains(s, "download complete"),
		strings.Contains(s, "already exists"),
		strings.Contains(s, "pull complete"):
		return "Verifying"
	case strings.Contains(s, "pulling"),
		strings.Contains(s, "waiting"),
		strings.Contains(s, "retrying"):
		return "Pulling"
	default:
		return ""
	}
}

// LoadResult is the outcome of a tar upload.
type LoadResult struct {
	Ref string `json:"ref"`
}

// Load uploads a tar to one node and auto-tags it.
func (s *Service) Load(ctx context.Context, nodeID int64, tar io.Reader, tag string) (*LoadResult, error) {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return nil, err
	}
	ref, err := s.gateway.ImageLoad(ctx, nodeID, tar, tag)
	if err != nil {
		return nil, err
	}
	return &LoadResult{Ref: ref}, nil
}

// Remove deletes an image; returns ErrImageInUse when referenced.
func (s *Service) Remove(ctx context.Context, nodeID int64, ref string) error {
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	if err := s.gateway.ImageRemove(ctx, nodeID, ref); err != nil {
		if errors.Is(err, ErrImageInUse) {
			return err
		}
		return fmt.Errorf("remove image %s: %w", ref, err)
	}
	return nil
}

// ErrImageInUse is surfaced as HTTP 4090 when referenced by containers.
var ErrImageInUse = errors.New("image in use: referenced by containers")

// ErrInvalidImage 表示上传的 tar 不是可载入的镜像归档（Docker 在 200 流里
// 返回 error 行）。映射为 4xx，而不是假成功或 500。
var ErrInvalidImage = errors.New("invalid image archive")
