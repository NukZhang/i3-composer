package pipeline

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

type BacklogPreviewRequest struct {
	Method string
	Path   string
	Body   string
}

type BacklogPreviewResponse struct {
	Status      int
	ContentType string
	Body        string
}

// ExecuteBacklogPreview 把操作交给原容器的 exec ID。即使地址在核对后被回收，也不会向后来的容器发送表单。
func (p *Pipeline) ExecuteBacklogPreview(ctx context.Context, runKey, env string, evidence BacklogImageRun, binaryDigest string, input BacklogPreviewRequest) (BacklogPreviewResponse, error) {
	if (env != "dev" && env != "test") || !backlogRunKeyPattern.MatchString(runKey) ||
		!backlogSHA256.MatchString(binaryDigest) || !backlogSHA256.MatchString(evidence.ImageDigest) ||
		!backlogDockerID.MatchString(evidence.ContainerID) {
		return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览缺少有效的容器与镜像身份")
	}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	run, err := backlogDockerRunFor(ctx, runKey, env, binaryDigest)
	if err != nil {
		return BacklogPreviewResponse{}, err
	}
	defer run.engine.client.CloseIdleConnections()
	container, err := run.inspectContainer(ctx, evidence.ContainerID)
	if err != nil {
		return BacklogPreviewResponse{}, err
	}
	address, err := run.previewBase(container)
	if err != nil || address != evidence.PreviewURL || container.ID != evidence.ContainerID ||
		container.Image != evidence.ImageDigest || !run.matchesLabels(container.Config.Labels) {
		return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览容器已变化")
	}

	var process struct{ ID string }
	options := map[string]any{
		"AttachStdin": true, "AttachStdout": true, "AttachStderr": true, "Tty": false,
		"Cmd": []string{"/service", "--i3-backlog-preview"},
	}
	if err := run.engine.json(ctx, http.MethodPost, "/containers/"+container.ID+"/exec", options, &process); err != nil {
		return BacklogPreviewResponse{}, err
	}
	if !backlogDockerID.MatchString(process.ID) {
		return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览缺少有效的执行进程")
	}
	return run.engine.executePreview(ctx, process.ID, input)
}

func (engine backlogEngine) executePreview(ctx context.Context, id string, input BacklogPreviewRequest) (BacklogPreviewResponse, error) {
	const options = `{"Detach":false,"Tty":false}`
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://docker"+backlogDockerAPI+"/exec/"+id+"/start", bytes.NewBufferString(options))
	if err != nil {
		return BacklogPreviewResponse{}, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "tcp")
	resp, err := engine.client.Do(req)
	if err != nil {
		return BacklogPreviewResponse{}, err
	}
	defer resp.Body.Close()
	stream, ok := resp.Body.(io.ReadWriteCloser)
	if resp.StatusCode != http.StatusSwitchingProtocols || !ok {
		return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览未能连接原容器的执行进程（HTTP %d）", resp.StatusCode)
	}
	stop := context.AfterFunc(ctx, func() { _ = stream.Close() })
	defer stop()
	// 表单仅通过 exec 标准输入发送，容器命令行和运行账本不保存请求值。
	if err := json.NewEncoder(stream).Encode(input); err != nil {
		return BacklogPreviewResponse{}, err
	}
	var data bytes.Buffer
	for {
		var header [8]byte
		_, err := io.ReadFull(stream, header[:])
		if err == io.EOF {
			break
		}
		if err != nil {
			return BacklogPreviewResponse{}, err
		}
		size := int64(binary.BigEndian.Uint32(header[4:]))
		if size > 384<<10 || int64(data.Len())+size > 384<<10 {
			return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览输出超过上限")
		}
		switch header[0] {
		case 1:
			_, err = io.CopyN(&data, stream, size)
		case 2:
			_, err = io.CopyN(io.Discard, stream, size)
		default:
			return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览进程返回了未知输出")
		}
		if err != nil {
			return BacklogPreviewResponse{}, err
		}
	}
	var out BacklogPreviewResponse
	if err := json.Unmarshal(data.Bytes(), &out); err != nil || out.Status < 100 || out.Status > 599 {
		return BacklogPreviewResponse{}, fmt.Errorf("Backlog 预览未取得原容器的服务响应")
	}
	return out, nil
}
