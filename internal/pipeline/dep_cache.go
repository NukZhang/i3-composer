package pipeline

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/store"
)

var errCache = errors.New("依赖未审批、未同步或离线制品校验失败")

func cachePaths(d domain.Dependency) (string, []string) {
	if d.Ecosystem == "npm" {
		return os.Getenv("I3_APPROVED_NPM_CACHE"), []string{d.Coord + "/-/" + filepath.Base(d.Coord) + "-" + d.Version + ".tgz"}
	}
	g, a, _ := strings.Cut(d.Coord, ":")
	prefix := strings.ReplaceAll(g, ".", "/") + "/" + a + "/" + d.Version + "/" + a + "-" + d.Version
	return os.Getenv("I3_APPROVED_M2_CACHE"), []string{prefix + ".pom", prefix + ".jar"}
}

// 只有运维同步入口读取镜像源，地址不从提案或业务工程读取，禁止重定向。
func readMirror(ctx context.Context, base, path string) ([]byte, error) {
	var stream io.ReadCloser
	if filepath.IsAbs(base) {
		root, err := os.OpenRoot(base)
		if err != nil {
			return nil, err
		}
		defer root.Close()
		f, err := root.Open(path)
		if err != nil {
			return nil, err
		}
		stream = f
	} else {
		u, err := url.Parse(base)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" {
			return nil, errCache
		}
		req, err := http.NewRequestWithContext(ctx, "GET", u.JoinPath(path).String(), nil)
		if err != nil {
			return nil, err
		}
		client := http.Client{Timeout: time.Minute, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		stream = res.Body
		if res.StatusCode != 200 {
			stream.Close()
			return nil, errCache
		}
	}
	defer stream.Close()
	const limit = 128 << 20
	b, err := io.ReadAll(io.LimitReader(stream, limit+1))
	if err != nil || len(b) > limit {
		return nil, errCache
	}
	return b, nil
}

// npm --offline 不负责约束 git 和本地路径解析。传递依赖只能是普通注册表版本范围。
var registryRange = regexp.MustCompile(`^[0-9a-zA-Z.*~^+<>=| -]+$`)

func validateArtifact(d domain.Dependency, files [][]byte) error {
	if d.Ecosystem == "maven" {
		var pom struct {
			XMLName       xml.Name `xml:"project"`
			Group         string   `xml:"groupId"`
			Artifact      string   `xml:"artifactId"`
			Version       string   `xml:"version"`
			ParentGroup   string   `xml:"parent>groupId"`
			ParentVersion string   `xml:"parent>version"`
		}
		if xml.Unmarshal(files[0], &pom) != nil {
			return errCache
		}
		if pom.Group == "" {
			pom.Group = pom.ParentGroup
		}
		if pom.Version == "" {
			pom.Version = pom.ParentVersion
		}
		if pom.Group+":"+pom.Artifact != d.Coord || pom.Version != d.Version {
			return errCache
		}
		_, err := zip.NewReader(bytes.NewReader(files[1]), int64(len(files[1])))
		return err
	}
	gz, err := gzip.NewReader(bytes.NewReader(files[0]))
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(io.LimitReader(gz, 512<<20))
	found := false
	for {
		h, err := tr.Next()
		if err == io.EOF && found {
			return nil
		}
		if err != nil || !filepath.IsLocal(h.Name) || filepath.Clean(h.Name) != strings.TrimSuffix(h.Name, "/") || strings.Contains(h.Name, "/node_modules/") || h.Name == "package/npm-shrinkwrap.json" || !strings.HasPrefix(h.Name, "package/") || h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeDir {
			return errCache
		}
		if h.Name == "package/package.json" {
			var pkg struct {
				Name, Version                                        string
				Dependencies, OptionalDependencies, PeerDependencies map[string]string
			}
			if found || h.Size > 1<<20 || json.NewDecoder(tr).Decode(&pkg) != nil || pkg.Name != d.Coord || pkg.Version != d.Version {
				return errCache
			}
			for _, deps := range []map[string]string{pkg.Dependencies, pkg.OptionalDependencies, pkg.PeerDependencies} {
				for name, version := range deps {
					dep := domain.Dependency{Ecosystem: "npm", Coord: name, Version: "1.0.0"}
					if !dep.Valid() || !registryRange.MatchString(version) {
						return errCache
					}
				}
			}
			found = true
		}
	}
}
func depDigest(files [][]byte) string {
	h := sha256.New()
	for _, b := range files {
		if len(files) > 1 {
			fmt.Fprintf(h, "%d:", len(b))
		}
		h.Write(b)
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

// SyncDepCache 从 I3_MAVEN_MIRROR 或 I3_NPM_MIRROR（绝对目录或受控 HTTPS 根）
// 导入单一锁定版本。传递依赖不隐式获批，缺少的制品须单独审批并声明。
func SyncDepCache(ctx context.Context, e store.DepWhitelistEntry) (string, error) {
	if !e.Valid() || e.Status != "approved" {
		return "", errCache
	}
	d := e.Dependency()
	root, paths := cachePaths(d)
	if !filepath.IsAbs(root) {
		return "", errCache
	}
	base := os.Getenv("I3_" + strings.ToUpper(d.Ecosystem) + "_MIRROR")
	var files [][]byte
	for _, path := range paths {
		b, err := readMirror(ctx, base, path)
		if err != nil {
			return "", err
		}
		files = append(files, b)
	}
	if err := validateArtifact(d, files); err != nil {
		return "", err
	}
	digest := depDigest(files)
	// 同一审批不能静默替换为内容不同的同版本制品。
	if e.SHA256 != "" && e.SHA256 != digest {
		return "", errCache
	}
	if err := os.MkdirAll(root, 0750); err != nil {
		return "", err
	}
	tmp, err := os.MkdirTemp(root, ".sync-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	for i, b := range files {
		if err := os.WriteFile(filepath.Join(tmp, filepath.Base(paths[i])), b, 0444); err != nil {
			return "", err
		}
	}
	dest := filepath.Join(root, digest)
	if err := os.Rename(tmp, dest); err != nil {
		for i, b := range files {
			old, err := os.ReadFile(filepath.Join(dest, filepath.Base(paths[i])))
			if err != nil || !bytes.Equal(old, b) {
				return "", errCache
			}
		}
	}
	return digest, nil
}

// 只向本轮临时目录复制声明过的坐标。撤销后即使共享卷仍有文件也不再挂载。
func (p *Pipeline) overlay(ctx context.Context, eco, manifest, dir string) ([]string, error) {
	b, err := os.ReadFile(manifest)
	if err != nil {
		return nil, err
	}
	var needed []domain.Dependency
	if err := domain.CheckBuildDependencies(eco, string(b), func(d domain.Dependency) bool { needed = append(needed, d); return true }); err != nil {
		return nil, err
	}
	if len(needed) == 0 {
		return nil, nil
	}
	if p.Log == nil {
		return nil, errCache
	}
	facts, err := p.Log.Load(ctx, "integrations")
	if err != nil {
		return nil, err
	}
	return materializeDeps(store.ProjectDepWhitelist(facts), needed, dir)
}
func materializeDeps(view store.DepWhitelistView, needed []domain.Dependency, dir string) ([]string, error) {
	var paths []string
	for _, d := range needed {
		digest := view.CacheDigest(d)
		if !d.Valid() || digest == "" {
			return nil, errCache
		}
		root, names := cachePaths(d)
		if !filepath.IsAbs(root) {
			return nil, errCache
		}
		var files [][]byte
		for _, name := range names {
			b, err := os.ReadFile(filepath.Join(root, digest, filepath.Base(name)))
			if err != nil {
				return nil, errCache
			}
			files = append(files, b)
		}
		if depDigest(files) != digest {
			return nil, errCache
		}
		for i, name := range names {
			path := filepath.Join(dir, name)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, files[i], 0444); err != nil {
				return nil, err
			}
			paths = append(paths, path)
		}
	}
	return paths, nil
}

func attachModules(ctx context.Context, base, link, tmp string, packages []string) error {
	if len(packages) == 0 {
		return os.Symlink(base, link)
	}
	// 在空项目中只装本地包，忽略所有生命周期脚本和工程自带的 npm 配置。
	if err := os.WriteFile(filepath.Join(tmp, "package.json"), []byte(`{"private":true}`), 0600); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "npm", append([]string{"install", "--offline", "--ignore-scripts", "--no-audit", "--no-fund", "--cache", filepath.Join(tmp, "cache")}, packages...)...)
	cmd.Dir = tmp
	cmd.Env = append(nodeEnv(), "HOME="+tmp, "npm_config_offline=true")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("npm 离线安装失败：%w", err)
	}
	modules := filepath.Join(tmp, "node_modules")
	if err := linkToolchain(base, modules); err != nil {
		return err
	}
	return os.Symlink(modules, link)
}

func linkToolchain(base, modules string) error {
	entries, err := os.ReadDir(base)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		if strings.HasPrefix(name, "@") {
			target := filepath.Join(modules, name)
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			if err := linkToolchain(filepath.Join(base, name), target); err != nil {
				return err
			}
			continue
		}
		if err := os.Symlink(filepath.Join(base, name), filepath.Join(modules, name)); err != nil {
			return err
		}
	}
	return nil
}
