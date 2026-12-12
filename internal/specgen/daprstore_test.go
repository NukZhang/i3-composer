package specgen

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/zhangkun/i3-composer/internal/builder"
	"github.com/zhangkun/i3-composer/internal/deployer"
	"github.com/zhangkun/i3-composer/internal/domain"
)

type mockDaprStateServer struct {
	server  *httptest.Server
	mu      sync.Mutex
	stores  map[string]map[string]json.RawMessage
	methods map[string]int
}

func newMockDaprStateServer(t *testing.T) *mockDaprStateServer {
	t.Helper()
	m := &mockDaprStateServer{
		stores:  map[string]map[string]json.RawMessage{},
		methods: map[string]int{},
	}
	m.server = httptest.NewServer(http.HandlerFunc(m.handle))
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockDaprStateServer) port() string {
	u, err := url.Parse(m.server.URL)
	if err != nil {
		return ""
	}
	return u.Port()
}

func (m *mockDaprStateServer) handle(w http.ResponseWriter, r *http.Request) {
	const prefix = "/v1.0/state/"
	if !strings.HasPrefix(r.URL.Path, prefix) {
		http.NotFound(w, r)
		return
	}
	rest := strings.TrimPrefix(r.URL.Path, prefix)
	storeName, key, hasKey := strings.Cut(rest, "/")
	if storeName == "" {
		http.Error(w, "missing store name", http.StatusBadRequest)
		return
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.methods[r.Method+":"+storeName]++
	if m.stores[storeName] == nil {
		m.stores[storeName] = map[string]json.RawMessage{}
	}

	switch r.Method {
	case http.MethodPost:
		if hasKey && key != "" {
			http.Error(w, "unexpected key on POST", http.StatusBadRequest)
			return
		}
		var items []struct {
			Key   string          `json:"key"`
			Value json.RawMessage `json:"value"`
		}
		if err := json.NewDecoder(r.Body).Decode(&items); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		for _, item := range items {
			m.stores[storeName][item.Key] = slices.Clone(item.Value)
		}
		w.WriteHeader(http.StatusNoContent)
	case http.MethodGet:
		if !hasKey || key == "" {
			http.Error(w, "missing key", http.StatusBadRequest)
			return
		}
		val, ok := m.stores[storeName][key]
		if !ok {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(val)
	case http.MethodDelete:
		if !hasKey || key == "" {
			http.Error(w, "missing key", http.StatusBadRequest)
			return
		}
		delete(m.stores[storeName], key)
		w.WriteHeader(http.StatusNoContent)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (m *mockDaprStateServer) hasKey(storeName, key string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	_, ok := m.stores[storeName][key]
	return ok
}

func (m *mockDaprStateServer) methodCount(method, storeName string) int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.methods[method+":"+storeName]
}

func TestGoDaprStoreAdapterCRUDAndFallback(t *testing.T) {
	mock := newMockDaprStateServer(t)
	files := generate(t, visitorSpec("访客", "承包商"))
	if strings.TrimSpace(files["internal/daprstore/store.go"]) == "" {
		t.Fatal("Go 规格模板应生成 internal/daprstore/store.go")
	}
	if check := domain.CheckGoStructure(files); len(check.Failures) != 0 {
		t.Fatalf("集成 daprstore 后结构检查失败：%v", check.Failures)
	}

	// 在生成的 Go 模块内加入针对 mock Dapr State Store 的真实读写/列表/更新/删除测试。
	withAdapterTest := maps.Clone(files)
	withAdapterTest["internal/daprstore/store_test.go"] = `package daprstore

import (
	"errors"
	"maps"
	"os"
	"testing"

	"i3/specservice/internal/domain"
)

func TestStoreCRUDViaDaprHTTP(t *testing.T) {
	if !Enabled() {
		t.Fatal("配置 DAPR_HTTP_PORT 后 Enabled() 应返回 true")
	}
	store, err := OpenFromEnv()
	if err != nil {
		t.Fatalf("OpenFromEnv 失败: %v", err)
	}
	first, err := store.Create(map[string]string{"visitor": "张三", "kind": "访客"})
	if err != nil || first.ID == "" {
		t.Fatalf("Create #1 失败: rec=%+v err=%v", first, err)
	}
	second, err := store.Create(map[string]string{"visitor": "李四", "kind": "访客"})
	if err != nil || second.ID == "" {
		t.Fatalf("Create #2 失败: rec=%+v err=%v", second, err)
	}
	found, err := store.Find(first.ID)
	if err != nil || found.ID != first.ID || !maps.Equal(found.Fields, first.Fields) {
		t.Fatalf("Find 失败: got=%+v err=%v", found, err)
	}
	listed, err := store.List()
	if err != nil || len(listed) != 2 {
		t.Fatalf("List 应返回 2 条记录，实际 len=%d err=%v", len(listed), err)
	}
	updated, err := store.Update(first.ID, map[string]string{"visitor": "张三(已更新)", "kind": "访客"})
	if err != nil || updated.Fields["visitor"] != "张三(已更新)" {
		t.Fatalf("Update 失败: got=%+v err=%v", updated, err)
	}
	afterUpdate, err := store.Find(first.ID)
	if err != nil || afterUpdate.Fields["visitor"] != "张三(已更新)" {
		t.Fatalf("Update 后 Find 未读到最新值: got=%+v err=%v", afterUpdate, err)
	}
	if err := store.Delete(first.ID); err != nil {
		t.Fatalf("Delete 失败: %v", err)
	}
	if _, err := store.Find(first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("Delete 后 Find 应返回 ErrNotFound，实际 %v", err)
	}
	if err := store.Delete(first.ID); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("重复 Delete 应返回 ErrNotFound，实际 %v", err)
	}
	remaining, err := store.List()
	if err != nil || len(remaining) != 1 || remaining[0].ID != second.ID {
		t.Fatalf("Delete 后 List 应仅剩 second，实际 %+v err=%v", remaining, err)
	}
	if _, err := store.Find("not-a-valid-id"); !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("非法 ID 应返回 ErrNotFound，实际 %v", err)
	}

	// 验证 DAPR_HTTP_ENDPOINT + 自定义 DAPR_STATE_STORE 优先级。
	t.Setenv("DAPR_HTTP_ENDPOINT", os.Getenv("TEST_CUSTOM_DAPR_ENDPOINT"))
	t.Setenv("DAPR_STATE_STORE", "customstore")
	custom, err := OpenFromEnv()
	if err != nil {
		t.Fatalf("自定义端点 OpenFromEnv 失败: %v", err)
	}
	rec, err := custom.Create(map[string]string{"visitor": "王五", "kind": "访客"})
	if err != nil {
		t.Fatalf("自定义 store Create 失败: %v", err)
	}
	if got, err := custom.Find(rec.ID); err != nil || got.Fields["visitor"] != "王五" {
		t.Fatalf("自定义 store Find 失败: got=%+v err=%v", got, err)
	}
}
`

	dir := materialize(t, withAdapterTest)
	t.Setenv("DAPR_HTTP_PORT", mock.port())
	t.Setenv("DAPR_HTTP_ENDPOINT", "")
	t.Setenv("DAPR_STATE_STORE", "statestore")
	t.Setenv("TEST_CUSTOM_DAPR_ENDPOINT", mock.server.URL)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	testOut, err := builder.Test(ctx, dir)
	if err != nil {
		t.Fatalf("Go 模块含 Dapr 适配器测试失败: %v\n%s", err, testOut.Output)
	}
	if !slices.Contains(testOut.Passed, "TestStoreCRUDViaDaprHTTP") {
		t.Fatalf("未执行 TestStoreCRUDViaDaprHTTP: passed=%v", testOut.Passed)
	}
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		if mock.methodCount(method, "statestore") == 0 {
			t.Fatalf("mock Dapr statestore 未收到 %s 请求", method)
		}
	}
	if mock.methodCount(http.MethodPost, "customstore") == 0 || mock.methodCount(http.MethodGet, "customstore") == 0 {
		t.Fatalf("mock Dapr customstore 未收到 POST/GET 请求")
	}

	// 编译真实 Go 二进制，验证配置 DAPR_HTTP_PORT 时无需 I3_SPEC_DATA_DIR 即可持久化到 Dapr。
	buildDir := materialize(t, files)
	build, err := builder.BuildPackage(ctx, buildDir, "./cmd/service")
	if err != nil {
		t.Fatal(err)
	}

	d := deployer.New()
	t.Cleanup(d.StopAll)

	t.Setenv("I3_SPEC_DATA_DIR", "")
	t.Setenv("DAPR_HTTP_PORT", mock.port())
	t.Setenv("DAPR_HTTP_ENDPOINT", "")
	t.Setenv("DAPR_STATE_STORE", "statestore")

	inst, err := d.Deploy(ctx, "visitors-dapr", "sit", build.Digest, build.Digest, build.Binary, "DAPR_HTTP_PORT="+mock.port())
	if err != nil {
		t.Fatalf("启用 DAPR_HTTP_PORT 部署 Go 服务失败: %v", err)
	}
	wantFields := map[string]string{"visitor": "赵六", "kind": "访客"}
	created := post(t, inst.URL, wantFields, http.StatusCreated)
	checkRecord(t, created, "", wantFields)
	if !mock.hasKey("statestore", "record:"+created.ID) {
		t.Fatalf("Go 服务未将记录写入 Dapr statestore，key=record:%s", created.ID)
	}

	// 重启进程（仍无 I3_SPEC_DATA_DIR），证明数据完全经由 Dapr State Store 持久读回。
	inst2, err := d.Deploy(ctx, "visitors-dapr", "sit", build.Digest, build.Digest, build.Binary, "DAPR_HTTP_PORT="+mock.port())
	if err != nil {
		t.Fatalf("重启 Dapr 模式 Go 服务失败: %v", err)
	}
	got := request(t, http.MethodGet, inst2.URL+"/records/"+created.ID, "", http.StatusOK)
	checkRecord(t, got, created.ID, wantFields)

	// 回退验证：清空 Dapr 环境变量后，无缝回退到本地文件目录且不再触发 Dapr 请求。
	postsBeforeFallback := mock.methodCount(http.MethodPost, "statestore")
	localDir := filepath.Join(t.TempDir(), "fallback-data")
	t.Setenv("DAPR_HTTP_PORT", "")
	t.Setenv("DAPR_HTTP_ENDPOINT", "")
	t.Setenv("I3_SPEC_DATA_DIR", localDir)

	instLocal, err := d.Deploy(ctx, "visitors-local", "test", build.Digest, build.Digest, build.Binary)
	if err != nil {
		t.Fatalf("无 Dapr 环境变量回退文件存储部署失败: %v", err)
	}
	localFields := map[string]string{"visitor": "钱七", "kind": "访客"}
	localRec := post(t, instLocal.URL, localFields, http.StatusCreated)
	checkRecord(t, localRec, "", localFields)
	if _, err := os.Stat(filepath.Join(localDir, localRec.ID+".json")); err != nil {
		t.Fatalf("回退模式应持久化到本地文件目录: %v", err)
	}
	if mock.methodCount(http.MethodPost, "statestore") != postsBeforeFallback {
		t.Fatalf("回退文件模式不应再请求 Dapr State Store")
	}
}

func TestTypeScriptDaprStoreAdapterCRUDAndFallback(t *testing.T) {
	nodeBin, err := exec.LookPath("node")
	if err != nil {
		t.Skip("当前环境未安装 node，跳过 TypeScript 适配器运行时测试")
	}

	mock := newMockDaprStateServer(t)
	files, err := Files(visitorSpec("访客", "承包商"), domain.NodeLayeredV1)
	if err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(files["src/daprstore/store.ts"]) == "" {
		t.Fatal("TypeScript 规格模板应生成 src/daprstore/store.ts")
	}
	if strings.TrimSpace(files["src/filestore/store.ts"]) == "" {
		t.Fatal("TypeScript 规格模板应生成 src/filestore/store.ts")
	}

	dir := materialize(t, files)
	// 注册轻量 ESM 解析钩子，将相对路径的 .js（TypeScript NodeNext 约定）映射到对应 .ts 源码，
	// 以便在宿主机无 tsc 时直接用 Node 原生类型擦除运行真实源码。
	runnerPath := filepath.Join(dir, "verify_dapr_adapter.mjs")
	runnerCode := `import assert from 'node:assert/strict';
import { existsSync } from 'node:fs';
import { mkdtemp, readFile, rm } from 'node:fs/promises';
import { registerHooks } from 'node:module';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';

registerHooks({
  resolve(specifier, context, nextResolve) {
    if ((specifier.startsWith('./') || specifier.startsWith('../')) && specifier.endsWith('.js') && context.parentURL) {
      const candidate = new URL(specifier.replace(/\.js$/, '.ts'), context.parentURL);
      if (existsSync(fileURLToPath(candidate))) {
        return { url: candidate.href, shortCircuit: true };
      }
    }
    return nextResolve(specifier, context);
  },
});

const daprMod = await import(pathToFileURL(join(process.cwd(), 'src/daprstore/store.ts')).href);
const fileMod = await import(pathToFileURL(join(process.cwd(), 'src/filestore/store.ts')).href);

// 1) DaprRepository 完整 CRUD（通过 DAPR_HTTP_PORT -> /v1.0/state/statestore）
assert.equal(daprMod.isDaprEnabled(), true);
const daprRepo = daprMod.DaprRepository.openFromEnv();
const r1 = await daprRepo.create({ visitor: '张三', kind: '访客' });
const r2 = await daprRepo.create({ visitor: '李四', kind: '访客' });
assert.match(r1.id, /^[a-f0-9]{32}$/);
assert.deepEqual(await daprRepo.find(r1.id), r1);

const list1 = await daprRepo.list();
assert.equal(list1.length, 2);

const updated = await daprRepo.update(r1.id, { visitor: '张三(已改)', kind: '访客' });
assert.equal(updated?.fields.visitor, '张三(已改)');
assert.equal((await daprRepo.find(r1.id))?.fields.visitor, '张三(已改)');

assert.equal(await daprRepo.delete(r1.id), true);
assert.equal(await daprRepo.find(r1.id), undefined);
assert.equal(await daprRepo.delete(r1.id), false);

const list2 = await daprRepo.list();
assert.equal(list2.length, 1);
assert.equal(list2[0].id, r2.id);

// 2) FileRepository.open('') 在启用 DAPR_HTTP_PORT 时无需 I3_SPEC_DATA_DIR 即自动切换 DaprRepository
const viaOpen = await fileMod.FileRepository.open('');
assert.ok(viaOpen instanceof daprMod.DaprRepository);
const r3 = await viaOpen.create({ visitor: '王五', kind: '访客' });
assert.deepEqual(await viaOpen.find(r3.id), r3);

// 3) DAPR_HTTP_ENDPOINT + 自定义 DAPR_STATE_STORE
process.env.DAPR_HTTP_ENDPOINT = process.env.TEST_CUSTOM_DAPR_ENDPOINT;
process.env.DAPR_STATE_STORE = 'customstore';
const customRepo = await fileMod.openRepository('');
const rCustom = await customRepo.create({ visitor: '赵六', kind: '访客' });
assert.deepEqual(await customRepo.find(rCustom.id), rCustom);

// 4) 清空 Dapr 环境变量后无缝回退本地文件存储
delete process.env.DAPR_HTTP_PORT;
delete process.env.DAPR_HTTP_ENDPOINT;
delete process.env.DAPR_STATE_STORE;
assert.equal(daprMod.isDaprEnabled(), false);

await assert.rejects(() => fileMod.FileRepository.open(''), /必须配置 I3_SPEC_DATA_DIR/);

const localDir = await mkdtemp(join(tmpdir(), 'i3-ts-fallback-'));
try {
  const localRepo = await fileMod.FileRepository.open(localDir);
  assert.ok(localRepo instanceof fileMod.FileRepository);
  const localRec = await localRepo.create({ visitor: '钱七', kind: '访客' });
  const raw = JSON.parse(await readFile(join(localDir, localRec.id + '.json'), 'utf8'));
  assert.deepEqual(raw, localRec);
  assert.deepEqual(await localRepo.find(localRec.id), localRec);
} finally {
  await rm(localDir, { recursive: true, force: true });
}

console.log('TS_DAPR_OK');
`
	if err := os.WriteFile(runnerPath, []byte(runnerCode), 0o600); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, nodeBin, runnerPath)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"DAPR_HTTP_PORT="+mock.port(),
		"DAPR_HTTP_ENDPOINT=",
		"DAPR_STATE_STORE=statestore",
		"TEST_CUSTOM_DAPR_ENDPOINT="+mock.server.URL,
	)
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "TS_DAPR_OK") {
		t.Fatalf("TypeScript Dapr 适配器测试失败: err=%v\n%s", err, out)
	}
	for _, method := range []string{http.MethodPost, http.MethodGet, http.MethodDelete} {
		if mock.methodCount(method, "statestore") == 0 {
			t.Fatalf("TypeScript 适配器未向 mock Dapr statestore 发送 %s 请求", method)
		}
	}
	if mock.methodCount(http.MethodPost, "customstore") == 0 || mock.methodCount(http.MethodGet, "customstore") == 0 {
		t.Fatalf("TypeScript 适配器未向 mock Dapr customstore 发送 POST/GET 请求")
	}
}
