package container

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// 阶段十七 P0-4：容器文件上传/下载（Docker /containers/{id}/archive）。
// Service 层做安全闸门：env 隔离 + 路径校验 + nil gateway fail-closed；
// 实际传输经 agentmux 隧道透传（dockershim）。

// ErrBadPath 非法容器路径（非绝对路径或含 ".." 段）：sentinel 供
// errToStatus 映射为 422/4220。
var ErrBadPath = errors.New("invalid container path: must be absolute and must not contain \"..\"")

// validContainerPath 白名单校验：必须以 / 开头的绝对路径，且任一路径段
// 不得为 ".."。Docker archive 端点按原样解释路径，穿越校验必须在
// 触达节点前完成。
func validContainerPath(p string) bool {
	if p == "" || !strings.HasPrefix(p, "/") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

// DownloadFile streams a file/directory from the container as a tar archive
// (docker cp <id>:<path> -). The caller must Close the reader.
func (s *Service) DownloadFile(ctx context.Context, nodeID int64, containerID, path string) (io.ReadCloser, error) {
	if s.gateway == nil {
		return nil, fmt.Errorf("container file download unavailable: gateway not wired")
	}
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return nil, err
	}
	if !validContainerPath(path) {
		return nil, ErrBadPath
	}
	rc, err := s.gateway.ContainerDownloadFile(ctx, nodeID, containerID, path)
	if err != nil {
		return nil, fmt.Errorf("container file download: %w", err)
	}
	return rc, nil
}

// UploadFile writes a tar archive into the container filesystem at path
// (docker cp - <id>:<path>).
func (s *Service) UploadFile(ctx context.Context, nodeID int64, containerID, path string, content io.Reader) error {
	if s.gateway == nil {
		return fmt.Errorf("container file upload unavailable: gateway not wired")
	}
	if err := s.assertNodeEnv(ctx, nodeID); err != nil {
		return err
	}
	if !validContainerPath(path) {
		return ErrBadPath
	}
	if content == nil {
		return fmt.Errorf("upload content required")
	}
	if err := s.gateway.ContainerUploadFile(ctx, nodeID, containerID, path, content); err != nil {
		return fmt.Errorf("container file upload: %w", err)
	}
	return nil
}
