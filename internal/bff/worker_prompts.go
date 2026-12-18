package bff

import _ "embed"

// 提示词与交付约定一起随镜像发布，报告格式可在 Markdown 中直接评审。

//go:embed worker_prompts/shared.md
var workerCommonPrompt string

//go:embed worker_prompts/x-ba.md
var workerBAPrompt string

//go:embed worker_prompts/x-ui.md
var workerUIPrompt string

//go:embed worker_prompts/x-architect.md
var workerArchitectPrompt string

//go:embed worker_prompts/x-fe.md
var workerFEPrompt string

//go:embed worker_prompts/x-qa.md
var workerQAPrompt string

//go:embed worker_prompts/x-ops.md
var workerOpsPrompt string
