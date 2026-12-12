package pipeline

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode/utf8"

	"github.com/zhangkun/i3-composer/internal/artifacts"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/store"
)

const (
	// scratch-v2 在镜像内预置属主为 65532:65532 的 /data 目录，使空命名卷挂载时自动具备非 root 可写权限。
	backlogScratchPolicy       = "scratch-v2"
	backlogPolicyLabel         = "io.i3-composer.backlog-build-policy"
	backlogCommitLabel         = "io.i3-composer.backlog-commit"
	backlogTreeLabel           = "io.i3-composer.backlog-tree"
	backlogCommittedImageLabel = "io.i3-composer.backlog-committed-image"
	backlogBuildLogLimit       = 256 << 10
	backlogBuildRecordLimit    = 4 << 10
)

type backlogCommittedBuild struct {
	commit string
	tree   string
	binary string
	arch   string
}

func (b backlogCommittedBuild) key() string {
	identity := strings.Join([]string{backlogScratchPolicy, b.commit, b.tree, b.binary, b.arch}, "\x00")
	return strings.TrimPrefix(artifacts.DigestOf([]byte(identity)), "sha256:")
}

func (b backlogCommittedBuild) labels() map[string]string {
	return map[string]string{
		backlogPolicyLabel: backlogScratchPolicy,
		backlogCommitLabel: b.commit,
		backlogTreeLabel:   b.tree,
		backlogBinaryLabel: b.binary,
	}
}

// BuildBacklogCommittedImage builds on the configured local daemon and records its
// output before any container is created. The image and its original build log
// are reusable across runs with the same committed inputs.
func (p *Pipeline) BuildBacklogCommittedImage(ctx context.Context, runKey, env, binaryDigest, commitNumber, treeSHA string) (artifact store.BacklogBuildArtifact, err error) {
	if err := validateBacklogDockerScope(runKey, env); err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	if !backlogSHA256.MatchString(commitNumber) || !backlogSHA256.MatchString(treeSHA) {
		return store.BacklogBuildArtifact{}, fmt.Errorf("Backlog Docker 提交编号或树摘要格式非法")
	}
	binary, arch, err := p.readBacklogBinary(binaryDigest)
	if err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	engine, err := backlogDockerEngineFor()
	if err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	defer engine.client.CloseIdleConnections()

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	build := backlogCommittedBuild{commit: commitNumber, tree: treeSHA, binary: binaryDigest, arch: arch}
	path := p.backlogBuildRecordPath(build.key())
	lock, err := lockBacklogDocker(ctx, path+".lock")
	if err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	defer lock.Close()

	imageRun := backlogDockerRun{engine: engine, arch: arch, labels: build.labels()}
	cached, err := readBacklogBuildRecord(path)
	switch {
	case err == nil:
		if !validBacklogBuildArtifact(cached) || cached.BinaryDigest != binaryDigest {
			return store.BacklogBuildArtifact{}, fmt.Errorf("Backlog Docker 缓存中的构建产物不符")
		}
		err = imageRun.checkCommittedImage(ctx, cached.ImageDigest)
		if err == nil {
			if err := p.verifyBacklogBuildLog(cached.LogDigest); err != nil {
				return store.BacklogBuildArtifact{}, err
			}
			return cached, nil
		}
		if !backlogDockerStatus(err, http.StatusNotFound) {
			return store.BacklogBuildArtifact{}, err
		}
	case !errors.Is(err, os.ErrNotExist):
		return store.BacklogBuildArtifact{}, err
	}

	attempt := strings.ToLower(rand.Text())
	tag := "i3-backlog-committed:" + build.key() + "-" + attempt
	keep := false
	defer func() {
		if keep || ctx.Err() != nil {
			return
		}
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		if cleanupErr := imageRun.removeImage(cleanupCtx, tag, attempt); cleanupErr != nil {
			err = errors.Join(err, errors.New(logsafe.Text(cleanupErr.Error())))
		}
	}()

	var output strings.Builder
	imageID, err := imageRun.buildScratch(ctx, binary, tag, attempt, &output)
	if err != nil {
		return store.BacklogBuildArtifact{}, errors.New(logsafe.Text(err.Error()))
	}
	image, err := imageRun.inspectImage(ctx, imageID)
	if err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	if !imageRun.matchesCommittedImage(imageID, image) || image.Config.Labels[backlogBuildLabel] != attempt {
		return store.BacklogBuildArtifact{}, fmt.Errorf("Backlog Docker 构建镜像与提交或二进制不符")
	}
	logDigest, _, err := p.Store.Put([]byte(scrubBacklogBuildLog(output.String())))
	if err != nil {
		return store.BacklogBuildArtifact{}, fmt.Errorf("保存 Backlog Docker 构建日志：%w", err)
	}
	if err := p.verifyBacklogBuildLog(logDigest); err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	artifact = store.BacklogBuildArtifact{BinaryDigest: binaryDigest, ImageRef: imageID, ImageDigest: imageID, LogDigest: logDigest}
	if err := writeBacklogBuildRecord(path, artifact); err != nil {
		return store.BacklogBuildArtifact{}, err
	}
	keep = true
	return artifact, nil
}

// StartBacklogCommittedImage launches the exact daemon image pinned in the
// build artifact. A replay may recover only the same run's existing container.
func (p *Pipeline) StartBacklogCommittedImage(ctx context.Context, runKey, env string, artifact store.BacklogBuildArtifact) (BacklogImageRun, error) {
	if err := validateBacklogDockerScope(runKey, env); err != nil {
		return BacklogImageRun{}, err
	}
	if !validBacklogBuildArtifact(artifact) {
		return BacklogImageRun{}, fmt.Errorf("Backlog Docker 锁定镜像、二进制或日志摘要非法")
	}
	binary, arch, err := p.readBacklogBinary(artifact.BinaryDigest)
	if err != nil {
		return BacklogImageRun{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	run, err := p.backlogDockerRunFor(ctx, runKey, env, artifact.BinaryDigest)
	if err != nil {
		return BacklogImageRun{}, err
	}
	defer run.engine.client.CloseIdleConnections()
	run.arch = arch
	run.labels[backlogCommittedImageLabel] = artifact.ImageDigest

	image, err := run.inspectImage(ctx, artifact.ImageRef)
	if err != nil {
		return BacklogImageRun{}, err
	}
	build := backlogCommittedBuild{
		commit: image.Config.Labels[backlogCommitLabel], tree: image.Config.Labels[backlogTreeLabel],
		binary: artifact.BinaryDigest, arch: arch,
	}
	imageRun := backlogDockerRun{arch: arch, labels: build.labels()}
	if !backlogSHA256.MatchString(build.commit) || !backlogSHA256.MatchString(build.tree) ||
		!imageRun.matchesCommittedImage(artifact.ImageDigest, image) {
		return BacklogImageRun{}, fmt.Errorf("Backlog Docker 锁定镜像的构建证据不符")
	}
	recorded, err := readBacklogBuildRecord(p.backlogBuildRecordPath(build.key()))
	if err != nil {
		return BacklogImageRun{}, err
	}
	if recorded != artifact {
		return BacklogImageRun{}, fmt.Errorf("Backlog Docker 锁定镜像与原构建记录不符")
	}
	if err := p.verifyBacklogBuildLog(artifact.LogDigest); err != nil {
		return BacklogImageRun{}, err
	}

	// 按持久化数据卷维度加锁，序列化同 (ledgerPrefix, unitID, env) 的跨版本替换与挂载，避免双容器并发写同一卷。
	lock, err := lockBacklogDocker(ctx, p.backlogBuildRecordPath(run.volumeName)+".lock")
	if err != nil {
		return BacklogImageRun{}, err
	}
	defer lock.Close()
	return run.startCommitted(ctx, artifact.ImageDigest, int64(len(binary)))
}

func (r backlogDockerRun) startCommitted(ctx context.Context, imageID string, size int64) (out BacklogImageRun, err error) {
	current, err := r.inspectContainer(ctx, r.name)
	if err == nil {
		if !current.State.Running {
			if err := r.stopAndRemoveOldContainers(ctx, current.ID); err != nil {
				return BacklogImageRun{}, err
			}
		}
		return r.startCommittedContainer(ctx, current, imageID, size)
	}
	if !backlogDockerStatus(err, http.StatusNotFound) {
		return BacklogImageRun{}, err
	}
	if err := r.ensureVolume(ctx); err != nil {
		return BacklogImageRun{}, err
	}
	if err := r.stopAndRemoveOldContainers(ctx, ""); err != nil {
		return BacklogImageRun{}, err
	}
	id, err := r.createContainer(ctx, imageID)
	if err != nil {
		if ctx.Err() != nil {
			return BacklogImageRun{}, errors.Join(err, ctx.Err())
		}
		var response *backlogDockerHTTPError
		if errors.As(err, &response) && response.status != http.StatusConflict && response.status < 500 {
			return BacklogImageRun{}, err
		}
		// A lost or invalid response does not establish whether Docker created the container.
		// Check the exact name once, as with a name conflict. Only the verified create ID permits cleanup.
		current, readErr := r.inspectContainer(ctx, r.name)
		if backlogDockerStatus(readErr, http.StatusNotFound) {
			return BacklogImageRun{}, err
		}
		if readErr != nil {
			return BacklogImageRun{}, errors.Join(err, readErr)
		}
		out, startErr := r.startCommittedContainer(ctx, current, imageID, size)
		if startErr != nil {
			return BacklogImageRun{}, errors.Join(err, startErr)
		}
		return out, nil
	}
	current, err = r.inspectContainer(ctx, id)
	if err != nil {
		return BacklogImageRun{}, err
	}
	if current.ID != id || current.Image != imageID {
		return BacklogImageRun{}, fmt.Errorf("Docker 返回的 Backlog 容器与本次创建的范围或镜像不符")
	}
	out, err = r.startCommittedContainer(ctx, current, imageID, size)
	if err != nil && ctx.Err() == nil {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 25*time.Second)
		defer cancel()
		if cleanupErr := r.gracefulRemoveContainer(cleanupCtx, id); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("回收本次创建的 Backlog 容器：%w", cleanupErr))
		}
	}
	return out, err
}

func (r backlogDockerRun) startCommittedContainer(ctx context.Context, current backlogContainer, imageID string, size int64) (BacklogImageRun, error) {
	if current.Image != imageID || current.HostConfig.NetworkMode != r.network.Name {
		return BacklogImageRun{}, fmt.Errorf("Backlog Docker 容器的锁定镜像或预览网络不符")
	}
	if err := r.checkContainerBinary(ctx, current.ID, r.labels[backlogBinaryLabel], size); err != nil {
		return BacklogImageRun{}, err
	}
	return r.startAndProbe(ctx, current.ID, imageID)
}

func (r backlogDockerRun) checkCommittedImage(ctx context.Context, imageID string) error {
	image, err := r.inspectImage(ctx, imageID)
	if err != nil {
		return err
	}
	if !r.matchesCommittedImage(imageID, image) {
		return fmt.Errorf("Backlog Docker 缓存镜像与提交或二进制不符")
	}
	return nil
}

func (r backlogDockerRun) matchesCommittedImage(imageID string, image backlogImageInspect) bool {
	labels := image.Config.Labels
	return image.ID == imageID && r.matchesImage(image) && labels[backlogBuildLabel] != "" &&
		labels[backlogOwnerLabel] == "" && labels[backlogEnvLabel] == ""
}

func validBacklogBuildArtifact(artifact store.BacklogBuildArtifact) bool {
	return backlogSHA256.MatchString(artifact.BinaryDigest) && backlogSHA256.MatchString(artifact.ImageDigest) &&
		artifact.ImageRef == artifact.ImageDigest && backlogSHA256.MatchString(artifact.LogDigest)
}

func scrubBacklogBuildLog(output string) string {
	log := logsafe.Text(output)
	if len(log) <= backlogBuildLogLimit {
		return log
	}
	end := backlogBuildLogLimit
	for !utf8.RuneStart(log[end]) {
		end--
	}
	return log[:end]
}

func (p *Pipeline) verifyBacklogBuildLog(digest string) error {
	log, err := p.Store.Get(digest)
	if err != nil {
		return fmt.Errorf("核对 Backlog Docker 构建日志：%w", err)
	}
	if len(log) == 0 || len(log) > backlogBuildLogLimit {
		return fmt.Errorf("Backlog Docker 构建日志长度非法")
	}
	return nil
}

func (p *Pipeline) backlogBuildRecordPath(name string) string {
	return filepath.Join(p.Store.Root(), "backlog-committed-images", name)
}

func readBacklogBuildRecord(path string) (store.BacklogBuildArtifact, error) {
	var artifact store.BacklogBuildArtifact
	file, err := os.Open(path)
	if err != nil {
		return artifact, fmt.Errorf("读取 Backlog Docker 构建记录：%w", err)
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, backlogBuildRecordLimit+1))
	if err != nil {
		return artifact, fmt.Errorf("读取 Backlog Docker 构建记录：%w", err)
	}
	if len(raw) > backlogBuildRecordLimit || json.Unmarshal(raw, &artifact) != nil {
		return artifact, fmt.Errorf("Backlog Docker 构建记录格式非法")
	}
	return artifact, nil
}

func writeBacklogBuildRecord(path string, artifact store.BacklogBuildArtifact) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".build-")
	if err != nil {
		return fmt.Errorf("保存 Backlog Docker 构建记录：%w", err)
	}
	defer os.Remove(file.Name())
	writeErr := json.NewEncoder(file).Encode(artifact)
	if err := errors.Join(writeErr, file.Close()); err != nil {
		return fmt.Errorf("保存 Backlog Docker 构建记录：%w", err)
	}
	if err := os.Rename(file.Name(), path); err != nil {
		return fmt.Errorf("发布 Backlog Docker 构建记录：%w", err)
	}
	return nil
}

// Serialize identical builds and same-run starts across local worker processes.
// Close releases the lock even if the holding process is terminated.
func lockBacklogDocker(ctx context.Context, path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("创建 Backlog Docker 记录目录：%w", err)
	}
	lock, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("打开 Backlog Docker 记录锁：%w", err)
	}
	retry := time.NewTicker(50 * time.Millisecond)
	defer retry.Stop()
	for ctx.Err() == nil {
		err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			return lock, nil
		}
		if err != syscall.EWOULDBLOCK && err != syscall.EINTR {
			break
		}
		select {
		case <-ctx.Done():
		case <-retry.C:
		}
	}
	_ = lock.Close()
	return nil, fmt.Errorf("取得 Backlog Docker 记录锁：%w", errors.Join(ctx.Err(), err))
}
