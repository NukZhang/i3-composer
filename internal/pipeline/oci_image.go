package pipeline

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/artifacts"
)

type OCIBuilder interface {
	BuildAndPush(context.Context, OCIBuildRequest) (OCIBuildReceipt, error)
}
type OCIBuildRequest struct {
	Unit, Tag, Commit, ArtifactDigest, ManifestDigest, Kind string
	Payload                                                 []byte
}
type OCIBuildReceipt struct{ ImageRef, ImageDigest string }

type dockerOCIBuilder struct {
	engine           backlogEngine
	repository, auth string
}

var ociRepository = regexp.MustCompile(`^[a-z0-9][a-z0-9.-]*(:[0-9]+)?(/[a-z0-9]+([._-][a-z0-9]+)*)+$`)

func (r OCIBuildReceipt) Valid() bool {
	repo, digest, ok := strings.Cut(r.ImageRef, "@")
	return ok && ociRepository.MatchString(repo) && artifacts.ValidDigest(digest) && digest == r.ImageDigest
}

func NewOCIBuilder(repository, username, password string) (OCIBuilder, error) {
	if !ociRepository.MatchString(repository) || username == "" || password == "" {
		return nil, errors.New("OCI 仓库或凭据配置无效")
	}
	engine, err := backlogDockerEngineForEnv("I3_OCI_DOCKER_SOCKET")
	if err != nil {
		return nil, err
	}
	host, _, _ := strings.Cut(repository, "/")
	if host != "localhost" && !strings.ContainsAny(host, ".:") {
		return nil, errors.New("请指定完整的 OCI Registry 主机名，避免被识别为默认仓库命名空间")
	}
	auth, _ := json.Marshal(map[string]string{"serveraddress": host, "username": username, "password": password})
	return &dockerOCIBuilder{engine, repository, base64.URLEncoding.EncodeToString(auth)}, nil
}

func ociContext(r OCIBuildRequest) (*bytes.Buffer, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	add := func(name string, size int64, src io.Reader) error {
		if err := tw.WriteHeader(&tar.Header{Name: name, Size: size, Mode: 0755}); err != nil {
			return err
		}
		_, err := io.Copy(tw, src)
		return err
	}
	var dockerfile string
	switch r.Kind {
	case "go":
		if _, err := backlogBinaryArch(r.Payload); err != nil {
			return nil, err
		}
		dockerfile = "FROM scratch\nCOPY app /app\nENTRYPOINT [\"/app\"]\n"
	case "jar":
		dockerfile = "FROM eclipse-temurin:21-jre\nCOPY app /app.jar\nENTRYPOINT [\"java\",\"-jar\",\"/app.jar\"]\n"
	case "vue":
		dockerfile = "FROM nginx:alpine\nCOPY site/ /usr/share/nginx/html/\n"
		z, err := zip.NewReader(bytes.NewReader(r.Payload), int64(len(r.Payload)))
		if err != nil {
			return nil, err
		}
		remaining := uint64(256 << 20)
		index := false
		for _, f := range z.File {
			if f.FileInfo().IsDir() {
				continue
			}
			name := strings.TrimPrefix(f.Name, "dist/")
			if !fs.ValidPath(name) || !f.Mode().IsRegular() || f.UncompressedSize64 > remaining {
				return nil, errors.New("静态包路径或大小非法")
			}
			remaining -= f.UncompressedSize64
			index = index || name == "index.html"
			src, err := f.Open()
			if err != nil {
				return nil, err
			}
			err = add("site/"+name, int64(f.UncompressedSize64), src)
			src.Close()
			if err != nil {
				return nil, err
			}
		}
		if !index {
			return nil, errors.New("静态包缺少 index.html")
		}
	default:
		return nil, errors.New("不支持的 OCI 制品类型")
	}
	if r.Kind != "vue" {
		if err := add("app", int64(len(r.Payload)), bytes.NewReader(r.Payload)); err != nil {
			return nil, err
		}
	}
	if err := add("Dockerfile", int64(len(dockerfile)), strings.NewReader(dockerfile)); err != nil {
		return nil, err
	}
	return &buf, tw.Close()
}

// Engine 的错误流可能回显认证信息，错误只返回阶段和状态码。
func (b *dockerOCIBuilder) registry(ctx context.Context, method, path string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, method, "http://docker"+backlogDockerAPI+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Registry-Auth", b.auth)
	res, err := b.engine.client.Do(req)
	if err != nil {
		return nil, errors.New("OCI 仓库请求失败")
	}
	if res.StatusCode/100 != 2 {
		res.Body.Close()
		return nil, fmt.Errorf("OCI 仓库 HTTP %d", res.StatusCode)
	}
	return res.Body, nil
}

func ociStream(body io.ReadCloser) (string, error) {
	defer body.Close()
	d := json.NewDecoder(body)
	digest := ""
	for {
		var msg struct {
			Error       string
			ErrorDetail json.RawMessage
			Aux         struct{ Digest string }
		}
		err := d.Decode(&msg)
		if err == io.EOF {
			return digest, nil
		}
		if err != nil || msg.Error != "" || len(msg.ErrorDetail) > 0 {
			return "", errors.New("Docker Engine 执行失败")
		}
		if msg.Aux.Digest != "" {
			digest = msg.Aux.Digest
		}
	}
}

func (b *dockerOCIBuilder) BuildAndPush(ctx context.Context, r OCIBuildRequest) (OCIBuildReceipt, error) {
	var empty OCIBuildReceipt
	repo := b.repository + "/" + strings.ToLower(r.Unit)
	if !ociRepository.MatchString(repo) || r.Commit == "" || r.Tag == "" || !artifacts.ValidDigest(r.ManifestDigest) || artifacts.DigestOf(r.Payload) != r.ArtifactDigest {
		return empty, errors.New("OCI 构建证据无效")
	}
	body, err := ociContext(r)
	if err != nil {
		return empty, err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	labels, _ := json.Marshal(map[string]string{"org.ginloop.unit": r.Unit, "org.ginloop.tag": r.Tag, "org.ginloop.commit": r.Commit, "org.ginloop.artifact-digest": r.ArtifactDigest, "org.ginloop.manifest-digest": r.ManifestDigest})
	// 每次构建独占临时 tag，避免并发发布在 push 前替换同名本地镜像。
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return empty, err
	}
	tag := fmt.Sprintf("i3-%x", nonce)
	q := url.Values{"t": {repo + ":" + tag}, "labels": {string(labels)}, "rm": {"1"}}
	if r.Kind == "go" {
		arch, _ := backlogBinaryArch(r.Payload)
		q.Set("platform", "linux/"+arch)
	}
	res, err := b.engine.request(ctx, "POST", "/build?"+q.Encode(), "application/x-tar", body)
	if err != nil {
		return empty, errors.New("OCI 构建请求失败")
	}
	if _, err = ociStream(res.Body); err != nil {
		return empty, err
	}
	push, err := b.registry(ctx, "POST", "/images/"+repo+"/push?tag="+tag)
	if err != nil {
		return empty, err
	}
	digest, err := ociStream(push)
	if err != nil || !artifacts.ValidDigest(digest) {
		return empty, errors.New("推送未返回不可变镜像摘要")
	}
	ref := repo + "@" + digest
	// 镜像配置的本地 ID 与仓库的 manifest digest 不同，按不可变引用回读后才能锁定。
	inspect, err := b.registry(ctx, "GET", "/distribution/"+ref+"/json")
	if err != nil {
		return empty, err
	}
	defer inspect.Close()
	var dist struct{ Descriptor struct{ Digest string } }
	if json.NewDecoder(inspect).Decode(&dist) != nil || dist.Descriptor.Digest != digest {
		return empty, errors.New("仓库回读摘要不一致")
	}
	return OCIBuildReceipt{ref, digest}, nil
}
