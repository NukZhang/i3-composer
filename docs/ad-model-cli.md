# AD 模型 CLI 后端

未配置 `I3_AGENT_API_KEY_FILE` 时，i3 Composer 可以用本机已安装并认证的 Claude Code CLI 作为平台员工的纯文本模型后端（Gitee #IL48ZS）。它接回原来的 `*agentexec.ChatModel` 接口，分阶段架构设计（A–F）、AI 草稿与平台员工等只做纯文本补全的入口不需要改调用方。

## 配置与优先级

1. `I3_AGENT_API_KEY_FILE` 已设置：保持原 HTTP OpenAI 兼容网关（方舟 Agent Plan），优先级最高。
2. `I3_AGENT_CLI` 为 `off` / `none` / `0`（大小写不敏感）：明确禁用模型，`WorkerModel` 保持 `nil`。
3. 否则启用 CLI 后端：
   - `I3_AGENT_CLI`：默认 `claude`，可填命令名或绝对路径。
   - `I3_AGENT_CLI_BIN`：覆盖可执行文件路径。
   - `I3_AGENT_MODEL`：仅显式设置时作为 `--model` 传入；未设置时沿用本机 claude 默认模型。未指定模型时 `Name()` 返回 `claude-code`。
   - `I3_AGENT_CLI_TIMEOUT`：单次调用超时秒数，缺省 10 分钟（不套用 HTTP 的 150 秒超时）。
4. 显式设置 `I3_AGENT_CLI` / `I3_AGENT_CLI_BIN` 但找不到可执行文件：启动报错。未显式设置且自动探测不到 `claude`：保持 `WorkerModel=nil`，接口仍返回「未配置 AI 模型网关」。

启动日志会输出一行实际后端（`http` / `cli` / `none`）与模型名，不包含任何密钥。凭据由本机 claude CLI 自己的环境配置提供，应用代码不读取、不落盘、不打印 token。

## 调用契约

每次纯文本补全启动一次 headless claude：

```
claude -p --output-format json --no-session-persistence \
  --tools '' --system-prompt '<system>' [--model <model>]
```

- 系统消息合并为 `--system-prompt`；用户任务从 stdin 写入。
- `cmd.Dir` 是新建的空临时目录，用完删除，防止仓库里的 `CLAUDE.md` / 项目指令混入提示词。
- 子进程继承当前进程环境；stderr 单独收集，出错时只带截断后的尾部。
- 解析单行 JSON：`result` 为空、`is_error=true`、`subtype!="success"` 或退出码非 0 都返回可读错误；`stop_reason=max_tokens` 返回包 `ErrOutputTruncated` 的错误，与 HTTP 后端同口径。
- `Tokens` 取 `usage` 四项合计（input + output + cache_creation + cache_read）；`Model` 取 `modelUsage` 第一个 key（缺省回落请求模型名 / `claude-code`）；`RequestID` 取 `session_id`。
- ctx 取消或超时会杀掉整个子进程组（不遗留孤儿 claude）。

## 排查方法

- 先看启动日志的「平台员工模型后端」行，确认 `backend=cli` 与实际模型名。
- 确认本机 `claude` 可执行且已认证；`I3_AGENT_CLI` 显式配置但路径错误会在启动时直接失败。
- 模型调用失败时，运行记录 / 阶段失败诊断里会带 stderr 尾部；需要完整复现时可用同一组参数手动执行上面的命令。
- 主流程验证可用 `python3`/`curl` 调 `POST /api/projects/{id}/design/runs` 并轮询运行记录；详见 [selftest-model-cli 自测报告](selftest-model-cli/自测报告.md)（历史截图与原始 JSON 抓包已从 Git 仓库瘦身清理，保留文字报告结论）。

## 当前不支持

- 工具调用循环：`CompleteWithTools`、`doCompleteWithTools`、`RunToolLoop`、`RunToolLoopDetailed` 在 CLI 模式下返回固定错误「当前模型后端（CLI）不支持工具调用循环」，不静默降级、不 panic。依赖多轮 Tool Calling 的入口（如 AI 整改工具循环）仍需配置 HTTP 网关。
- 会话历史多轮格式：CLI 模式把非 system 消息按角色标签拼接后一次送入 stdin，不保持原生多轮工具状态。
- Codex CLI：本机 codex 不可用，当前只支持 claude CLI，不包含未验证的 codex 适配器。
