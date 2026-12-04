package container

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
)

// Draft is a persisted 4-step container creation draft (design §5.1).
type Draft struct {
	ID        int64           `json:"id"`
	UserID    int64           `json:"user_id"`
	Name      string          `json:"name"`
	NodeID    int64           `json:"node_id"`
	Image     string          `json:"image"`
	Step      int             `json:"step"` // 1..4
	Payload   json.RawMessage `json:"payload"`
	CreatedAt time.Time       `json:"created_at"`
	UpdatedAt time.Time       `json:"updated_at"`
}

// DraftStore persists drafts.
type DraftStore interface {
	Save(ctx context.Context, userID int64, name string, step int, payload json.RawMessage) (*Draft, error)
	Get(ctx context.Context, id int64) (*Draft, error)
	GetByUser(ctx context.Context, userID int64) ([]*Draft, error)
	Delete(ctx context.Context, id, userID int64) error
}

// DraftPayload is the JSON body shared by steps 1–3 of the wizard.
type DraftPayload struct {
	Name     string   `json:"name"`
	Image    string   `json:"image"`
	NodeID   int64    `json:"node_id"`
	Hostname string   `json:"hostname,omitempty"` // M18: empty → Name
	Step     int      `json:"step"`
	Ports    []Port   `json:"ports,omitempty"`
	EnvVars  []EnvVar `json:"env_vars,omitempty"`
	Workdir  string   `json:"workdir,omitempty"`
	Command  []string `json:"command,omitempty"`
	Restart  string   `json:"restart,omitempty"` // no|always|on-failure
	Mounts   []Mount  `json:"mounts,omitempty"`
	Network  Network  `json:"network,omitempty"`
	// 阶段十七 P0-3：资源限额（可选）。CPULimit 单位为核（如 1.5），
	// MemLimit 单位为 MiB；0/负值表示不限额。
	CPULimit float64 `json:"cpu_limit,omitempty"`
	MemLimit int     `json:"mem_limit_mb,omitempty"`
}

// Port is a host:container port mapping (step 2).
type Port struct {
	Host      int    `json:"host"`
	Container int    `json:"container"`
	Protocol  string `json:"protocol"` // tcp | udp
}

// EnvVar is a container environment variable (step 2).
type EnvVar struct {
	K string `json:"k"`
	V string `json:"v"`
}

// Mount is a volume/bind/tmpfs mount entry (step 3).
type Mount struct {
	Type   string `json:"type"`   // volume | bind | tmpfs
	Source string `json:"source"` // volume name or host path
	Target string `json:"target"`
	Mode   string `json:"mode"` // rw | ro
}

// Network is step 4 network config.
type Network struct {
	Mode    string   `json:"mode"`    // e.g. dockops-net
	Aliases []string `json:"aliases"` // NetworkConnect aliases
}

// ErrDraftNotFound when a draft id does not exist.
var ErrDraftNotFound = errors.New("draft not found")

// ParsePayload decodes stored draft JSON safely.
func ParsePayload(raw json.RawMessage) (*DraftPayload, error) {
	if len(raw) == 0 {
		return nil, errors.New("empty payload")
	}
	var p DraftPayload
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("decode payload: %w", err)
	}
	return &p, nil
}

// AssembleDockerPayload maps a draft payload to Docker's create request body.
// Ports → HostConfig.PortBindings; Mounts → Binds/Volumes/tmpfs + volume pre-create;
// Network → HostConfig.NetworkMode + NetworkingConfig aliases.
func AssembleDockerPayload(p *DraftPayload) map[string]any {
	portBindings := map[string]any{}
	exposed := []string{}
	for _, pt := range p.Ports {
		if pt.Host <= 0 || pt.Container <= 0 {
			continue
		}
		key := fmt.Sprintf("%d/%s", pt.Container, defaultStr(pt.Protocol, "tcp"))
		exposed = append(exposed, key)
		portBindings[key] = []any{
			map[string]any{"HostPort": fmt.Sprintf("%d", pt.Host)},
		}
	}
	_ = exposed

	binds := []string{}
	volumes := map[string]any{}
	// Docker's HostConfig.Tmpfs is map[target]options ({"\/tmp": ""}), not an
	// array; an array is rejected with "cannot unmarshal array into ... Tmpfs".
	tmpfs := map[string]string{}
	for _, m := range p.Mounts {
		switch m.Type {
		case "bind":
			mode := ""
			if m.Mode == "ro" {
				mode = ":ro"
			}
			binds = append(binds, m.Source+":"+m.Target+mode)
		case "volume":
			// Named volume mounts use the same source:target[:ro] syntax as
			// binds. HostConfig.Volumes only declares anonymous volumes at the
			// target path and silently drops the source, so the wizard's
			// chosen volume was never mounted and could be deleted as unused.
			mode := ""
			if m.Mode == "ro" {
				mode = ":ro"
			}
			binds = append(binds, m.Source+":"+m.Target+mode)
			// Volume existence handled by Create() pre-step
		case "tmpfs":
			tmpfs[m.Target] = ""
		}
	}

	restartPolicy := map[string]any{"Name": defaultStr(p.Restart, "no")}
	if p.Restart == "on-failure" {
		restartPolicy["MaximumRetryCount"] = 3
	}

	body := map[string]any{
		"Image":      p.Image,
		"Hostname":   defaultStr(p.Hostname, p.Name),
		"Name":       p.Name,
		"Env":        envList(p.EnvVars),
		"WorkingDir": p.Workdir,
		"HostConfig": map[string]any{
			"PortBindings":    portBindings,
			"PublishAllPorts": false,
			"Binds":           binds,
			"Volumes":         volumes,
			"Tmpfs":           tmpfs,
			"RestartPolicy":   restartPolicy,
			"NetworkMode":     p.Network.Mode,
		},
	}
	if len(p.Command) > 0 {
		body["Cmd"] = p.Command
	}
	// 阶段十七 P0-3：资源限额只在填写了合法值时输出（零/负/NaN 不输出，
	// 否则 Docker 会以零值限额拒绝创建）。NanoCpus 单位 1e-9 核，
	// Memory 单位字节；HostConfig 是共享 map，需断言后写入。
	hc := body["HostConfig"].(map[string]any)
	if p.CPULimit > 0 && !math.IsNaN(p.CPULimit) && !math.IsInf(p.CPULimit, 0) {
		hc["NanoCpus"] = int64(p.CPULimit * 1e9)
	}
	if p.MemLimit > 0 {
		hc["Memory"] = int64(p.MemLimit) * 1024 * 1024
	}
	if p.Network.Mode != "" && len(p.Network.Aliases) > 0 {
		body["NetworkingConfig"] = map[string]any{
			"EndpointsConfig": map[string]any{
				p.Network.Mode: map[string]any{"Aliases": p.Network.Aliases},
			},
		}
	}
	return body
}

func envList(vars []EnvVar) []string {
	out := make([]string, 0, len(vars))
	for _, v := range vars {
		if v.K == "" {
			continue
		}
		out = append(out, strings.ReplaceAll(v.K, " ", "_")+"="+v.V)
	}
	return out
}

func defaultStr(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
