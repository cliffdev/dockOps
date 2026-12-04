package dockershim

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/cliffdev/dockops/internal/agentmux"
	"github.com/cliffdev/dockops/internal/container"
	"github.com/cliffdev/dockops/internal/image"
	nw "github.com/cliffdev/dockops/internal/network"
	"github.com/cliffdev/dockops/internal/node"
	"github.com/cliffdev/dockops/internal/volume"
	containerapi "github.com/moby/moby/api/types/container"
	"github.com/moby/moby/client"
)

// AgentNodeClient implements the four domain gateways over the agent tunnel.
// Every Docker operation is a multiplexed stream on the node agent's outbound
// websocket connection, bridged to the node's local docker.sock. Row-level
// data is decoded via JSON to stay stable against SDK type churn.
type AgentNodeClient struct {
	repo    node.NodeRepo
	tunnels *agentmux.Pool
	// nodeInfo caches a node's name/env: list pages resolve both for every
	// row, which used to cost two SELECTs per container per refresh.
	infoMu      sync.Mutex
	infoCache   map[int64]cachedNodeInfo
	nodeInfoTTL time.Duration
}

// defaultNodeInfoTTL keeps a node rename/env change visible within half a
// minute without hammering the database on every list refresh.
const defaultNodeInfoTTL = 30 * time.Second

type cachedNodeInfo struct {
	name  string
	env   string
	until time.Time
}

// NewAgentNodeClient wires the production gateway over agent tunnels.
func NewAgentNodeClient(repo node.NodeRepo, tunnels *agentmux.Pool) *AgentNodeClient {
	return &AgentNodeClient{repo: repo, tunnels: tunnels, infoCache: make(map[int64]cachedNodeInfo)}
}

// Compile-time assertion: AgentNodeClient satisfies every domain gateway.
var (
	_ container.DockerGateway = (*AgentNodeClient)(nil)
	_ image.Gateway           = (*AgentNodeClient)(nil)
	_ volume.Gateway          = (*AgentNodeClient)(nil)
	_ nw.Gateway              = (*AgentNodeClient)(nil)
	_ node.FactsCollector     = (*AgentNodeClient)(nil)
	_ node.EnginePinger       = (*AgentNodeClient)(nil)
)

func (c *AgentNodeClient) NodeName(ctx context.Context, nodeID int64) string {
	name, _ := c.nodeInfo(ctx, nodeID)
	return name
}

func (c *AgentNodeClient) NodeEnv(ctx context.Context, nodeID int64) string {
	_, env := c.nodeInfo(ctx, nodeID)
	return env
}

// nodeInfo resolves a node's display name and environment, memoised per node
// for nodeInfoTTL. A failed lookup is not cached: a transient DB error must
// not blank the node name for half a minute.
func (c *AgentNodeClient) nodeInfo(ctx context.Context, nodeID int64) (string, string) {
	now := time.Now()
	c.infoMu.Lock()
	if e, ok := c.infoCache[nodeID]; ok && now.Before(e.until) {
		c.infoMu.Unlock()
		return e.name, e.env
	}
	c.infoMu.Unlock()

	n, err := c.repo.GetByID(ctx, nodeID)
	if err != nil {
		return "", ""
	}
	ttl := c.nodeInfoTTL
	if ttl <= 0 {
		ttl = defaultNodeInfoTTL
	}
	c.infoMu.Lock()
	if c.infoCache == nil {
		c.infoCache = make(map[int64]cachedNodeInfo)
	}
	c.infoCache[nodeID] = cachedNodeInfo{name: n.Name, env: n.Env, until: now.Add(ttl)}
	c.infoMu.Unlock()
	return n.Name, n.Env
}

// Ping tests the node's docker engine over the agent tunnel (heartbeats,
// node connection tests). Distinguishes reachable vs unreachable nodes.
func (c *AgentNodeClient) Ping(ctx context.Context, nodeID int64) error {
	fwd, err := c.forwarder(ctx, nodeID)
	if err != nil {
		return err
	}
	defer fwd.Close()
	return fwd.Ping(ctx)
}

// PingNode satisfies node.EnginePinger (service-level connection test).
func (c *AgentNodeClient) PingNode(ctx context.Context, nodeID int64) error {
	return c.Ping(ctx, nodeID)
}

// NodeFacts reads the engine specification (GET /info): docker version, OS,
// CPU cores and total memory. Used to fill the node spec columns; any error
// leaves the stored values untouched.
func (c *AgentNodeClient) NodeFacts(ctx context.Context, nodeID int64) (node.Facts, error) {
	info, err := c.apiDo(ctx, nodeID, "GET", "/info", nil)
	if err != nil {
		return node.Facts{}, err
	}
	return node.Facts{
		DockerVersion: strOpt(info, "ServerVersion"),
		OSName:        strOpt(info, "OperatingSystem"),
		CPUCores:      int(numOpt(info, "NCPU")),
		MemTotal:      int64(numOpt(info, "MemTotal")),
	}, nil
}

// ─── docker client resolution ───

func (c *AgentNodeClient) forwarder(ctx context.Context, nodeID int64) (*EngineForwarder, error) {
	if _, err := c.repo.GetByID(ctx, nodeID); err != nil {
		return nil, fmt.Errorf("node %d: %w", nodeID, node.ErrNodeNotFound)
	}
	sess, err := c.tunnels.Get(nodeID)
	if err != nil {
		return nil, err
	}
	return NewEngineForwarder(SessionDialer(sess))
}

func (c *AgentNodeClient) dockerClient(ctx context.Context, nodeID int64) (*client.Client, error) {
	fwd, err := c.forwarder(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return fwd.Docker, nil
}

// apiDo issues a raw REST call against the node docker engine (stable surface).
func (c *AgentNodeClient) apiDo(ctx context.Context, nodeID int64, method, path string, body any) (map[string]any, error) {
	fwd, err := c.forwarder(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://dockops.local"+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := fwd.HTTPClient().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var out map[string]any
	_ = json.NewDecoder(resp.Body).Decode(&out)
	if resp.StatusCode >= 400 {
		msg, _ := out["message"].(string)
		if msg == "" {
			msg = resp.Status
		}
		return out, fmt.Errorf("%s", msg)
	}
	return out, nil
}

// ─── container domain ───

type sdkContainerSummary struct {
	ID      string     `json:"Id"`
	Names   []string   `json:"Names"`
	Image   string     `json:"Image"`
	ImageID string     `json:"ImageID"`
	Command string     `json:"Command"`
	Created int64      `json:"Created"`
	Status  string     `json:"Status"`
	Ports   []sdkPort  `json:"Ports"`
	Mounts  []sdkMount `json:"Mounts"`
}

type sdkMount struct {
	Type        string `json:"Type"`
	Name        string `json:"Name"`
	Source      string `json:"Source"`
	Destination string `json:"Destination"`
}

type sdkPort struct {
	IP          string `json:"IP"`
	PrivatePort int    `json:"PrivatePort"`
	PublicPort  int    `json:"PublicPort"`
	Type        string `json:"Type"`
}

func (c *AgentNodeClient) ContainerList(ctx context.Context, nodeID int64) ([]container.Row, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	out := make([]container.Row, 0, len(res.Items))
	for _, item := range res.Items {
		var s sdkContainerSummary
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		row := container.Row{
			ID:      shortID(s.ID),
			Name:    trimSlash(s.Names),
			Image:   s.Image,
			Status:  s.Status,
			Created: createdAt(s.Created),
		}
		var parts []string
		for _, p := range s.Ports {
			if p.PublicPort > 0 {
				parts = append(parts, fmt.Sprintf("%s:%d->%d/%s", p.IP, p.PublicPort, p.PrivatePort, p.Type))
			}
		}
		row.Ports = strings.Join(parts, ", ")
		out = append(out, row)
	}
	return out, nil
}

func (c *AgentNodeClient) ContainerInspect(ctx context.Context, nodeID int64, id string) (map[string]any, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerInspect(ctx, id, client.ContainerInspectOptions{})
	if err != nil {
		return nil, err
	}
	var m map[string]any
	if err := json.Unmarshal(res.Raw, &m); err != nil {
		return nil, err
	}
	return m, nil
}

func (c *AgentNodeClient) ContainerAction(ctx context.Context, nodeID int64, id string, action string) error {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return err
	}
	switch action {
	case "start":
		_, err = dc.ContainerStart(ctx, id, client.ContainerStartOptions{})
	case "stop":
		// SIGTERM with 10s grace (design 2.1): docker stop default already sends
		// SIGTERM then SIGKILL; we keep the 10s Wait semantics explicit.
		_, err = dc.ContainerStop(ctx, id, client.ContainerStopOptions{Timeout: intPtr(10)})
	case "restart":
		_, err = dc.ContainerRestart(ctx, id, client.ContainerRestartOptions{})
	default:
		return fmt.Errorf("unsupported action %q", action)
	}
	return err
}

func (c *AgentNodeClient) ContainerRemove(ctx context.Context, nodeID int64, id string, force bool) error {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return err
	}
	_, err = dc.ContainerRemove(ctx, id, client.ContainerRemoveOptions{Force: force, RemoveVolumes: false})
	return err
}

func (c *AgentNodeClient) ContainerStats(ctx context.Context, nodeID int64, id string) (map[string]any, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerStats(ctx, id, client.ContainerStatsOptions{Stream: false})
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var m map[string]any
	if err := json.NewDecoder(res.Body).Decode(&m); err != nil {
		return nil, err
	}
	return m, nil
}

func (c *AgentNodeClient) ContainerLogs(ctx context.Context, nodeID int64, id string, tail int, follow bool) (io.ReadCloser, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerLogs(ctx, id, client.ContainerLogsOptions{
		ShowStdout: true, ShowStderr: true, Follow: follow, Tail: strconv.Itoa(tail),
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// ─── 容器文件传输（阶段十七 P0-4）───

// ContainerDownloadFile streams a path from the container filesystem as a tar
// archive (Docker /containers/{id}/archive GET). The archive stream passes
// through the agentmux tunnel unchanged — the Agent is a byte bridge to the
// node's docker.sock, so no agent-side change is required.
func (c *AgentNodeClient) ContainerDownloadFile(ctx context.Context, nodeID int64, id, path string) (io.ReadCloser, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.CopyFromContainer(ctx, id, client.CopyFromContainerOptions{SourcePath: path})
	if err != nil {
		return nil, err
	}
	return res.Content, nil
}

// ContainerUploadFile writes a tar stream into the container filesystem
// (Docker /containers/{id}/archive PUT). path is the destination directory.
func (c *AgentNodeClient) ContainerUploadFile(ctx context.Context, nodeID int64, id, path string, content io.Reader) error {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return err
	}
	_, err = dc.CopyToContainer(ctx, id, client.CopyToContainerOptions{
		DestinationPath: path,
		Content:         content,
	})
	return err
}

type sdkPortBinding struct {
	HostPort string `json:"HostPort"`
}

func (c *AgentNodeClient) ContainerPorts(ctx context.Context, nodeID int64) ([]container.NodePorts, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	out := []container.NodePorts{}
	for _, item := range res.Items {
		var s sdkContainerSummary
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		for _, p := range s.Ports {
			if p.PublicPort > 0 {
				out = append(out, container.NodePorts{
					Container:  shortID(s.ID),
					HostPort:   p.PublicPort,
					Container_: p.PrivatePort,
					Protocol:   p.Type,
				})
			}
		}
	}
	return out, nil
}

// containerCreatePath builds the create request path. Docker takes the
// container name from ?name=; a "Name" field in the body is ignored, which
// silently produced random names (and broke search by draft name).
func containerCreatePath(payload map[string]any) string {
	name, _ := payload["Name"].(string)
	if name == "" {
		return "/containers/create"
	}
	return "/containers/create?name=" + url.QueryEscape(name)
}

func (c *AgentNodeClient) ContainerCreate(ctx context.Context, nodeID int64, payload map[string]any) (string, error) {
	out, err := c.apiDo(ctx, nodeID, "POST", containerCreatePath(payload), payload)
	if err != nil {
		return "", err
	}
	id, _ := out["Id"].(string)
	if id == "" {
		return "", fmt.Errorf("docker create: missing Id in response")
	}
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return id, err
	}
	if _, err := dc.ContainerStart(ctx, id, client.ContainerStartOptions{}); err != nil {
		return id, fmt.Errorf("container created but start failed: %w", err)
	}
	return id, nil
}

// VolumeEnsure creates the named volume if absent (container wizard pre-step).
func (c *AgentNodeClient) VolumeEnsure(ctx context.Context, nodeID int64, name string) error {
	return c.VolumeCreate(ctx, nodeID, name, "local", nil)
}

func (c *AgentNodeClient) VolumeCreate(ctx context.Context, nodeID int64, name, driver string, opts map[string]any) error {
	_, err := c.apiDo(ctx, nodeID, "POST", "/volumes/create", map[string]any{"Name": name, "Driver": driver, "Options": opts})
	return err
}

// ─── image domain ───

type sdkImageEntry struct {
	ID       string   `json:"Id"`
	RepoTags []string `json:"RepoTags"`
	Size     int64    `json:"Size"`
	Created  int64    `json:"Created"`
}

func (c *AgentNodeClient) ImageList(ctx context.Context, nodeID int64) ([]image.RawImage, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]image.RawImage, 0, len(res.Items))
	for _, item := range res.Items {
		var s sdkImageEntry
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		out = append(out, image.RawImage{ID: s.ID, RepoTags: s.RepoTags, Size: s.Size, Created: s.Created})
	}
	return out, nil
}

func (c *AgentNodeClient) ImagePull(ctx context.Context, nodeID int64, ref, registryAuth string, emit func(progress map[string]any)) error {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return err
	}
	// registryAuth is base64-encoded {"username","password","serveraddress"};
	// the SDK forwards it as X-Registry-Auth. Empty means anonymous pull.
	resp, err := dc.ImagePull(ctx, ref, client.ImagePullOptions{RegistryAuth: registryAuth})
	if err != nil {
		return err
	}
	defer resp.Close()
	for m, err := range resp.JSONMessages(ctx) {
		if err != nil {
			return err
		}
		var p map[string]any
		b, _ := json.Marshal(m)
		if err := json.Unmarshal(b, &p); err != nil {
			continue
		}
		emit(p)
	}
	return nil
}

func (c *AgentNodeClient) ImageLoad(ctx context.Context, nodeID int64, tar io.Reader, tag string) (string, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return "", err
	}
	res, err := dc.ImageLoad(ctx, tar)
	if err != nil {
		return "", err
	}
	defer res.Close()
	body, _ := io.ReadAll(res)
	if msg := extractLoadError(body); msg != "" {
		return "", fmt.Errorf("%w: %s", image.ErrInvalidImage, msg)
	}
	return extractLoadedRef(body, tag), nil
}

// extractLoadError returns Docker's streamed error (HTTP 200 + {"error":...})
// for a failed /images/load, or "" when the stream is clean.
func extractLoadError(body []byte) string {
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		var p struct {
			Error  string `json:"error"`
			Detail struct {
				Message string `json:"message"`
			} `json:"errorDetail"`
		}
		if err := json.Unmarshal([]byte(line), &p); err != nil || p.Error == "" {
			continue
		}
		if p.Detail.Message != "" {
			return p.Detail.Message
		}
		return p.Error
	}
	return ""
}

func extractLoadedRef(body []byte, fallbackTag string) string {
	for _, line := range strings.Split(string(body), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, `{"stream":"Loaded image:`) {
			v := strings.TrimPrefix(line, `{"stream":"Loaded image:`)
			v = strings.TrimSuffix(v, `"}`)
			return strings.TrimSpace(v)
		}
	}
	if fallbackTag != "" {
		return fallbackTag
	}
	return ""
}

// containersUsingImage returns the names (or short ids) of containers that
// reference the image. Used to turn an in-use image delete into 409/4090 with
// the referencing containers listed, independent of Docker's error wording.
func containersUsingImage(ref, imageID string, items []containerapi.Summary) []string {
	var out []string
	for _, c := range items {
		if imageID == "" || (c.ImageID != imageID && c.Image != ref) {
			continue
		}
		if len(c.Names) > 0 {
			out = append(out, strings.TrimPrefix(c.Names[0], "/"))
		} else if len(c.ID) >= 12 {
			out = append(out, c.ID[:12])
		} else {
			out = append(out, c.ID)
		}
	}
	return out
}

func (c *AgentNodeClient) ImageRemove(ctx context.Context, nodeID int64, ref string) error {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return err
	}
	// Pre-check references: Docker 29 reports a 409 conflict whose text
	// ("is using its referenced image") did not match the legacy substring
	// check, so in-use deletes surfaced as 500 instead of 409/4090.
	imageID := ""
	if ins, ierr := dc.ImageInspect(ctx, ref); ierr == nil {
		imageID = ins.ID
	}
	if imageID != "" {
		if list, lerr := dc.ContainerList(ctx, client.ContainerListOptions{All: true}); lerr == nil {
			if names := containersUsingImage(ref, imageID, list.Items); len(names) > 0 {
				return fmt.Errorf("%w: %s", image.ErrImageInUse, strings.Join(names, ", "))
			}
		}
	}
	_, err = dc.ImageRemove(ctx, ref, client.ImageRemoveOptions{Force: false})
	if err != nil {
		msg := err.Error()
		if strings.Contains(msg, "image is being used") || strings.Contains(msg, "still has") ||
			strings.Contains(msg, "is using its referenced image") {
			return fmt.Errorf("%w: %s", image.ErrImageInUse, msg)
		}
	}
	return err
}

// ─── volume domain ───

type sdkVolumeEntry struct {
	Name       string         `json:"Name"`
	Driver     string         `json:"Driver"`
	Mountpoint string         `json:"Mountpoint"`
	Options    map[string]any `json:"Options"`
	CreatedAt  string         `json:"CreatedAt"`
}

func (c *AgentNodeClient) VolumeList(ctx context.Context, nodeID int64) ([]volume.RawVolume, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.VolumeList(ctx, client.VolumeListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]volume.RawVolume, 0, len(res.Items))
	for _, item := range res.Items {
		var s sdkVolumeEntry
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		out = append(out, volume.RawVolume{
			Name: s.Name, Driver: s.Driver, Mountpoint: s.Mountpoint, CreatedAt: s.CreatedAt,
		})
	}
	return out, nil
}

// VolumeRefCounts maps volume name → number of containers (incl. stopped)
// mounting it, for one node. Built from the container list summaries, so a
// whole page costs one ContainerList call instead of one inspect per volume.
func (c *AgentNodeClient) VolumeRefCounts(ctx context.Context, nodeID int64) (map[string]int, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	counts := make(map[string]int, len(res.Items))
	for _, item := range res.Items {
		var s sdkContainerSummary
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		for _, m := range s.Mounts {
			if m.Type == "volume" && m.Name != "" {
				counts[m.Name]++
			}
		}
	}
	return counts, nil
}

func (c *AgentNodeClient) VolumeDetail(ctx context.Context, nodeID int64, name string) (volume.RawVolumeDetail, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return volume.RawVolumeDetail{}, err
	}
	res, err := dc.VolumeInspect(ctx, name, client.VolumeInspectOptions{})
	if err != nil {
		return volume.RawVolumeDetail{}, err
	}
	var s sdkVolumeEntry
	if b, merr := json.Marshal(res.Volume); merr == nil {
		_ = json.Unmarshal(b, &s)
	}
	return volume.RawVolumeDetail{Name: s.Name, Driver: s.Driver, Options: s.Options}, nil
}

func (c *AgentNodeClient) VolumeRemove(ctx context.Context, nodeID int64, name string) error {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return err
	}
	_, err = dc.VolumeRemove(ctx, name, client.VolumeRemoveOptions{})
	return err
}

// ─── volume export（手动导出卷数据备份）───

// VolumeExport streams the volume's data as a tar archive (Docker V1
// /containers/{id}/archive). It creates a temporary container that mounts the
// volume read-only at /export-src, streams the archive, and removes the
// container only when the stream is closed — removing it earlier would cut
// the daemon's tar stream mid-transfer.
func (c *AgentNodeClient) VolumeExport(ctx context.Context, nodeID int64, name string) (io.ReadCloser, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	return volumeExportStream(ctx, dc, name)
}

// volumeExportStream is the tunnel-independent core of VolumeExport (tests
// drive it against a fake engine over httptest).
func volumeExportStream(ctx context.Context, dc *client.Client, name string) (io.ReadCloser, error) {
	if name == "" {
		return nil, fmt.Errorf("volume export: volume name required")
	}
	base, err := pickExportBaseImage(ctx, dc)
	if err != nil {
		return nil, err
	}
	// 临时容器只创建不启动：archive 端点对已创建容器的挂载路径可用，
	// 不依赖镜像内的任何命令（用户镜像的 Entrypoint 不会干扰导出）。
	res, err := dc.ContainerCreate(ctx, client.ContainerCreateOptions{
		Image: base,
		HostConfig: &containerapi.HostConfig{
			Binds: []string{name + ":/export-src:ro"},
		},
	})
	if err != nil {
		return nil, fmt.Errorf("volume export: temp container: %w", err)
	}
	arch, err := dc.CopyFromContainer(ctx, res.ID, client.CopyFromContainerOptions{SourcePath: "/export-src"})
	if err != nil {
		_, _ = dc.ContainerRemove(ctx, res.ID, client.ContainerRemoveOptions{Force: true})
		return nil, fmt.Errorf("volume export: read volume data: %w", err)
	}
	return &exportStream{ReadCloser: arch.Content, dc: dc, id: res.ID}, nil
}

// exportStream removes the temp container when the archive stream is closed.
type exportStream struct {
	io.ReadCloser
	dc *client.Client
	id string
}

func (s *exportStream) Close() error {
	err := s.ReadCloser.Close()
	// 流已结束（或调用方放弃），强制删除临时容器；删除失败不掩盖流错误。
	_, rerr := s.dc.ContainerRemove(context.Background(), s.id, client.ContainerRemoveOptions{Force: true})
	if rerr != nil && err == nil {
		err = fmt.Errorf("volume export: cleanup temp container: %w", rerr)
	}
	return err
}

// pickExportBaseImage picks a locally available image to base the temp mount
// container on. busybox/alpine are preferred (small, POSIX); otherwise any
// local image works — the container is never started. No local image at all
// → ErrExportNoImage（操作员先 pull 一个基础镜像后重试）。
func pickExportBaseImage(ctx context.Context, dc *client.Client) (string, error) {
	res, err := dc.ImageList(ctx, client.ImageListOptions{})
	if err != nil {
		return "", fmt.Errorf("volume export: list images: %w", err)
	}
	fallback := ""
	for _, item := range res.Items {
		var s sdkImageEntry
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		ref := s.ID
		if len(s.RepoTags) > 0 {
			ref = s.RepoTags[0]
		}
		if fallback == "" {
			fallback = ref
		}
		for _, tag := range s.RepoTags {
			base := tag
			if i := strings.LastIndex(tag, ":"); i > 0 {
				base = tag[:i]
			}
			if base == "busybox" || base == "alpine" {
				return tag, nil
			}
		}
	}
	if fallback == "" {
		return "", ErrExportNoImage
	}
	return fallback, nil
}

// containersMountingVolume returns the containers whose mount points include
// the named volume. Docker's inspect output nests Binds under HostConfig, so
// the old top-level parse always saw zero mounts; the list summary carries
// resolved Mounts and is both correct and cheaper than per-container inspect.
func containersMountingVolume(name string, items []containerapi.Summary) []containerapi.Summary {
	var out []containerapi.Summary
	for _, c := range items {
		for _, m := range c.Mounts {
			if m.Type == "volume" && m.Name == name {
				out = append(out, c)
				break
			}
		}
	}
	return out
}

func (c *AgentNodeClient) VolumeMountedBy(ctx context.Context, nodeID int64, name string) ([]volume.MountUsage, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.ContainerList(ctx, client.ContainerListOptions{All: true})
	if err != nil {
		return nil, err
	}
	mounted := containersMountingVolume(name, res.Items)
	out := make([]volume.MountUsage, 0, len(mounted))
	for _, s := range mounted {
		out = append(out, volume.MountUsage{
			Name:      trimSlash(s.Names),
			Container: shortID(s.ID),
		})
	}
	return out, nil
}

// ─── network domain ───

type sdkNetworkEntry struct {
	ID         string                 `json:"Id"`
	Name       string                 `json:"Name"`
	Driver     string                 `json:"Driver"`
	Scope      string                 `json:"Scope"`
	Created    string                 `json:"Created"`
	Internal   bool                   `json:"Internal"`
	IPAM       *sdkIPAM               `json:"IPAM"`
	Options    map[string]any         `json:"Options"`
	Containers map[string]sdkEndpoint `json:"Containers"`
}

type sdkIPAM struct {
	Config []sdkIPAMConfig `json:"Config"`
}

type sdkIPAMConfig struct {
	Subnet  string `json:"Subnet"`
	Gateway string `json:"Gateway"`
}

type sdkEndpoint struct {
	Name        string   `json:"Name"`
	IPv4Address string   `json:"IPv4Address"`
	Aliases     []string `json:"Aliases"`
}

func (c *AgentNodeClient) NetworkList(ctx context.Context, nodeID int64) ([]nw.RawNetwork, error) {
	dc, err := c.dockerClient(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	res, err := dc.NetworkList(ctx, client.NetworkListOptions{})
	if err != nil {
		return nil, err
	}
	out := make([]nw.RawNetwork, 0, len(res.Items))
	for _, item := range res.Items {
		var s sdkNetworkEntry
		if b, merr := json.Marshal(item); merr == nil {
			_ = json.Unmarshal(b, &s)
		}
		subnet, gateway := "", ""
		if s.IPAM != nil && len(s.IPAM.Config) > 0 {
			subnet = s.IPAM.Config[0].Subnet
			gateway = s.IPAM.Config[0].Gateway
		}
		out = append(out, nw.RawNetwork{
			ID: s.ID, Name: s.Name, Driver: s.Driver, Scope: s.Scope, Subnet: subnet,
			Gateway: gateway, Internal: s.Internal, Containers: len(s.Containers),
			CreatedAt: s.Created,
		})
	}
	return out, nil
}

func (c *AgentNodeClient) NetworkCreate(ctx context.Context, nodeID int64, name string, driver string, opts map[string]any) error {
	body := map[string]any{"Name": name, "Driver": driver}
	if raw, ok := opts["ipam"].(map[string]any); ok {
		if cfgs, ok := raw["config"].([]any); ok && len(cfgs) > 0 {
			if m, ok := cfgs[0].(map[string]any); ok {
				body["IPAM"] = map[string]any{"Config": []any{m}}
			}
		}
	}
	if o, ok := opts["options"].(map[string]any); ok {
		body["Options"] = o
	}
	if b, ok := opts["internal"].(bool); ok && b {
		body["Internal"] = true
	}
	_, err := c.apiDo(ctx, nodeID, "POST", "/networks/create", body)
	return err
}

func (c *AgentNodeClient) NetworkRemove(ctx context.Context, nodeID int64, name string) error {
	_, err := c.apiDo(ctx, nodeID, "DELETE", "/networks/"+name, nil)
	return err
}

func (c *AgentNodeClient) NetworkDetail(ctx context.Context, nodeID int64, name string) (nw.RawNetworkDetail, error) {
	out, err := c.apiDo(ctx, nodeID, "GET", "/networks/"+name, nil)
	if err != nil {
		return nw.RawNetworkDetail{}, err
	}
	detail := nw.RawNetworkDetail{}
	if v, ok := out["Name"].(string); ok {
		detail.Name = v
	}
	if v, ok := out["Driver"].(string); ok {
		detail.Driver = v
	}
	if v, ok := out["Options"].(map[string]any); ok {
		detail.Options = v
	}
	if ipam, ok := out["IPAM"].(map[string]any); ok {
		if cfgs, ok := ipam["Config"].([]any); ok && len(cfgs) > 0 {
			if m, ok := cfgs[0].(map[string]any); ok {
				detail.IPAM = nw.IPAMConfig{
					Subnet:  strOpt(m, "Subnet"),
					Gateway: strOpt(m, "Gateway"),
				}
			}
		}
	}
	if containers, ok := out["Containers"].(map[string]any); ok {
		for _, ep := range containers {
			e, ok := ep.(map[string]any)
			if !ok {
				continue
			}
			ref := nw.ContainerRef{
				Name:    strOpt(e, "Name"),
				IPv4:    stripCidr(strOpt(e, "IPv4Address")),
				Aliases: strSliceOpt(e, "Aliases"),
			}
			detail.Containers = append(detail.Containers, ref)
		}
	}
	return detail, nil
}

func (c *AgentNodeClient) NetworkAttached(ctx context.Context, nodeID int64, name string) ([]nw.ContainerRef, error) {
	detail, err := c.NetworkDetail(ctx, nodeID, name)
	if err != nil {
		return nil, err
	}
	return detail.Containers, nil
}

// ─── pure helpers (unit-tested) ───

func shortID(id string) string {
	if len(id) > 12 {
		return id[:12]
	}
	return id
}

func trimSlash(names []string) string {
	for _, n := range names {
		return strings.TrimPrefix(n, "/")
	}
	return ""
}

// createdAt 把 Docker 的 Unix 秒时间戳转成 RFC3339 本地时间（M29）。
// 原始数字直接渲染到表格里既不可读，也无法被前端 time 组件解析。
func createdAt(ts int64) string {
	if ts == 0 {
		return ""
	}
	return time.Unix(ts, 0).Format(time.RFC3339)
}

func stripCidr(ip string) string {
	if i := strings.IndexByte(ip, '/'); i >= 0 {
		return ip[:i]
	}
	return ip
}

func strOpt(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

// numOpt reads a JSON number (Docker encodes integers as float64).
func numOpt(m map[string]any, key string) float64 {
	if v, ok := m[key].(float64); ok {
		return v
	}
	return 0
}

func strSliceOpt(m map[string]any, key string) []string {
	if v, ok := m[key].([]any); ok {
		out := make([]string, 0, len(v))
		for _, x := range v {
			if s, ok := x.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

func intPtr(i int) *int { return &i }

// ─── exec sessions ───

// ExecSessionImpl adapts docker exec hijacked sessions to the ws layer.
type ExecSessionImpl struct {
	attach client.ExecAttachResult
	dc     *client.Client
	fwd    *EngineForwarder // for resize REST calls
	execID string
	closed bool
	mu     sync.Mutex
}

// ExecAttach opens an interactive tty exec (/bin/sh) for a container.
func (c *AgentNodeClient) ExecAttach(ctx context.Context, nodeID int64, id string, cols, rows int) (*ExecSessionImpl, error) {
	fwd, err := c.forwarder(ctx, nodeID)
	if err != nil {
		return nil, err
	}
	dc := fwd.Docker
	created, err := dc.ExecCreate(ctx, id, client.ExecCreateOptions{
		Cmd:          []string{"/bin/sh"},
		AttachStdin:  true,
		AttachStdout: true,
		AttachStderr: true,
		TTY:          true,
		ConsoleSize:  client.ConsoleSize{Height: uint(rows), Width: uint(cols)},
	})
	if err != nil {
		return nil, err
	}
	attach, err := dc.ExecAttach(ctx, created.ID, client.ExecAttachOptions{
		TTY:         true,
		ConsoleSize: client.ConsoleSize{Height: uint(rows), Width: uint(cols)},
	})
	if err != nil {
		return nil, err
	}
	return &ExecSessionImpl{attach: attach, dc: dc, fwd: fwd, execID: created.ID}, nil
}

func (e *ExecSessionImpl) Read(buf []byte) (int, error) { return e.attach.Conn.Read(buf) }
func (e *ExecSessionImpl) Write(b []byte) error         { _, err := e.attach.Conn.Write(b); return err }

// resizeTimeout bounds one resize round-trip. Resizing happens on every
// terminal resize event; without a deadline a wedged tunnel blocks the
// caller (and its websocket goroutine) forever.
const resizeTimeout = 5 * time.Second

// Resize forwards the new dimensions to the docker exec (POST
// /exec/{id}/resize) — previously a documented no-op (phase 4.3).
func (e *ExecSessionImpl) Resize(cols, rows int) error {
	if e.execID == "" || e.fwd == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), resizeTimeout)
	defer cancel()
	return resizeExec(ctx, e.fwd.HTTPClient(), e.execID, cols, rows)
}

// resizeExec performs the resize call against the docker API over the tunnel.
// It applies its own deadline so callers cannot hang on a stuck tunnel.
func resizeExec(ctx context.Context, c *http.Client, execID string, cols, rows int) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, resizeTimeout)
	defer cancel()
	url := fmt.Sprintf("http://dockops.local/exec/%s/resize?h=%d&w=%d", execID, rows, cols)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return err
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}
func (e *ExecSessionImpl) Close() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return nil
	}
	e.closed = true
	e.attach.Close()
	return nil
}

// intPtr / sdkPortBinding referenced for completeness of the stable surface.
var _ = sdkPortBinding{}
