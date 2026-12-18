# 隔离实例的环境变量（convr2，对话工作台端到端重跑正式一轮）。
#
# 与既有实例全部隔离：应用端口 18150、Dapr 宿主端口 3535/50055、账本前缀 convr2/、
# workflow 名 convr2、state store keyPrefix convr2、会话 ID 独立。
# 用法：source docs/selftest-conv-e2e-rerun/scripts/app-env.sh
export ADDR=:18150
export DAPR_HTTP_ENDPOINT=http://127.0.0.1:3535
export DAPR_GRPC_ENDPOINT=127.0.0.1:50055
export LEDGER_PREFIX=convr2/
export WORKFLOW_NAME=convr2
export SEED_DEMO=0
export SESSION_KEY=convr2-session-key
export WORK_DIR=/tmp/convr2/work
export ARTIFACT_DIR=/tmp/convr2/artifacts
export I3_SESSION_TRANSCRIPT_DIR=/tmp/convr2/sessions
# WEB_DIR 指向本 worktree 的构建产物：被测前端必须与后端同一提交。
export WEB_DIR=/Users/nukzhang/orca/workspaces/i3-composer/conv-e2e-rerun/web/dist
# 本机没有真实模型凭据，key 文件内容就是 fixture-key，接本机夹具。
export I3_AGENT_API_KEY_FILE=/tmp/convr2/mock/model-key
export I3_AGENT_BASE_URL=http://127.0.0.1:18151
export I3_AGENT_MODEL=fixture-model
export I3_SESSION_DRAFT_REVISION=convr2-e2e
export BACKLOG_TEST_GO_IMAGE=local-go:1.24
export BACKLOG_RUN_DOCKER_SOCKET=/Users/nukzhang/.colima/default/docker.sock
export BACKLOG_TEST_DOCKER_SOCKET=/Users/nukzhang/.colima/default/docker.sock
export REQUIRE_PUBSUB=1
