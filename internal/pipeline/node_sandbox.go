package pipeline

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/zhangkun/i3-composer/internal/domain"
	"github.com/zhangkun/i3-composer/internal/logsafe"
	"github.com/zhangkun/i3-composer/internal/wf"
)

const nodeSandboxHardTimeoutSeconds = 100

const nodeSandboxProgram = `set -eu
unset NODE_PATH NODE_OPTIONS
node=/usr/local/bin/node
chain=/app/toolchains/node24
if [ "$("$node" --version)" != "$I3_TEST_NODE_RUNTIME" ]; then
  printf '%s\n' 'Node.js 版本与批准方案不符。' >&2
  exit 1
fi
"$node" --input-type=commonjs -e '
const { readFileSync } = require("node:fs");
const { createHash } = require("node:crypto");
const chain = process.argv[1];
function requireMatch(actual, expected, message) {
  if (actual !== expected) {
    console.error(message);
    process.exit(1);
  }
}
try {
  const digest = createHash("sha256").update(readFileSync(chain + "/package-lock.json")).digest("hex");
  requireMatch("sha256:" + digest, process.env.I3_TEST_NODE_LOCK, "TypeScript 工具链锁文件摘要与批准方案不符。");
  for (const [name, expected] of [
    ["typescript", process.env.I3_TEST_NODE_COMPILER],
    ["@types/node", process.env.I3_TEST_NODE_TYPES],
  ]) {
    const { version } = JSON.parse(readFileSync(chain + "/node_modules/" + name + "/package.json", "utf8"));
    requireMatch(version, expected, name + " 版本与批准方案不符。");
  }
} catch {
  console.error("无法读取镜像中的 TypeScript 工具链。");
  process.exit(1);
}' "$chain" >&2
work=$(mktemp -d /work/tmp/i3-node.XXXXXX)
if ! "$node" "$chain/node_modules/typescript/lib/tsc.js" \
  -p tsconfig.json --typeRoots "$chain/node_modules/@types" \
  --noEmitOnError --rootDir . --outDir "$work/dist" >&2; then
  printf '%s\n' 'tsc 编译失败。' >&2
  exit 1
fi
if [ ! -f "$work/dist/src/main.js" ]; then
  printf '%s\n' 'tsc 没有生成服务入口。' >&2
  exit 1
fi
set -- "$work"/dist/test/*.test.js
if [ ! -f "$1" ]; then
  printf '%s\n' 'tsc 没有生成可执行的 TypeScript 测试。' >&2
  exit 1
fi
printf '%s\n' '{"type":"module"}' > "$work/package.json"
cd "$work"
`

func (p *Pipeline) testNode(ctx context.Context, files map[string]string, plan *domain.ExecutionPlan) (wf.TestOut, error) {
	if err := plan.ValidateNode(); err != nil {
		return wf.TestOut{}, err
	}
	if files["tsconfig.json"] == "" || files["src/main.ts"] == "" {
		return wf.TestOut{}, fmt.Errorf("TypeScript 制品缺少 tsconfig.json 或 src/main.ts")
	}
	// 通过内联模块传递平台报告器，不在项目可写目录建立可替换的报告器文件。
	reporter := "data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(nodeReporter))
	program := nodeSandboxProgram + "exec \"$node\" --test --test-reporter '" + reporter + "' \"$@\""
	command := withNodeSandboxTimeout(program, nodeSandboxHardTimeoutSeconds)
	env := []string{
		"I3_TEST_NODE_RUNTIME=" + plan.Runtime,
		"I3_TEST_NODE_COMPILER=" + plan.Compiler,
		"I3_TEST_NODE_TYPES=" + plan.Types,
		"I3_TEST_NODE_LOCK=" + plan.LockSHA,
	}
	var stdout, stderr bytes.Buffer
	execution, err := runDeliveryNodeTestSandbox(ctx, "typescript-"+rand.Text(), files, command, env, &stdout, &stderr)
	out := wf.TestOut{Sandbox: execution.sandbox}
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	if err != nil {
		// 传输或输出未完整收集时不采用部分证据，也不把原始 Docker 错误写入报告。
		return out, errors.New(backlogSandboxReportError(err))
	}
	if execution.startedAt.IsZero() || execution.sandbox == "" {
		return out, fmt.Errorf("未取得 TypeScript 测试沙箱启动证据")
	}
	out.Output = logsafe.TestLog(stderr.String())
	evidence := out
	if err := collectNodeTestEvents(stdout.Bytes(), &evidence); err != nil {
		return out, err
	}
	if execution.exitCode != 0 {
		return evidence, fmt.Errorf("TypeScript 自动测试失败（退出码 %d）\n%s", execution.exitCode, out.Output)
	}
	if evidence.Total == 0 || evidence.Total != evidence.Pass {
		return evidence, fmt.Errorf("node:test 没有全部通过的有效用例")
	}
	return evidence, nil
}

func withNodeSandboxTimeout(program string, seconds int) string {
	quoted := "'" + strings.ReplaceAll(program, "'", "'\"'\"'") + "'"
	// 保留外层 shell 为 PID 1。timeout 只强制终止子进程，随后 PID 1 退出并回收容器内其余进程。
	return fmt.Sprintf(`timeout=/usr/bin/timeout
if [ ! -x "$timeout" ]; then timeout=/bin/timeout; fi
if [ ! -x "$timeout" ]; then
  printf '镜像缺少可信 timeout，无法安全运行 TypeScript 自动测试。\n' >&2
  exit 127
fi
status=0
"$timeout" -s KILL %d /bin/sh -euc %s || status=$?
exit "$status"`, seconds, quoted)
}

func collectNodeTestEvents(raw []byte, out *wf.TestOut) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var diagnostics logsafe.Redactor
	for {
		var result struct {
			Name, Message string
			IsCase, Pass  bool
		}
		err := decoder.Decode(&result)
		if err == io.EOF {
			return nil
		}
		if err != nil || result.Name == "" {
			return fmt.Errorf("Node 测试报告格式无效")
		}
		name, message := diagnostics.Text(result.Name), diagnostics.Text(result.Message)
		// 文件及套件的加载失败保留诊断，但只有用例事件参与计数。
		if result.IsCase {
			out.Total++
		}
		if result.IsCase && result.Pass {
			out.Pass++
			out.Passed = append(out.Passed, name)
		}
		if !result.Pass {
			out.Failures = append(out.Failures, strings.TrimSuffix(name+" "+message, " "))
		}
	}
}
