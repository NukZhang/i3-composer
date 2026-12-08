<script setup>
defineProps({
  evidence: { type: Object, default: null },
});

const changeKinds = { input: '输入引用', file: '文件' };
const changeTypes = { added: '新增', modified: '修改', deleted: '删除' };

function shortDigest(value) {
  if (!value) return '判不了';
  return value.length > 24 ? value.slice(0, 20) + '…' : value;
}
</script>

<template>
  <section class="commit-evidence" data-testid="backlog-commit-evidence" aria-label="原子提交证据" tabindex="-1">
    <h6>原子提交证据</h6>
    <p v-if="!evidence" class="small muted"><span>判不了</span>。此运行仅记录了提交包摘要。</p>
    <template v-else>
      <dl class="commit-facts">
        <dt>提交号</dt><dd data-commit-field="number"><code>{{ evidence.number }}</code></dd>
        <dt>提交树摘要</dt>
        <dd data-commit-field="tree-sha">
          <code :title="evidence.treeSha">{{ evidence.treeSha === evidence.number ? shortDigest(evidence.treeSha) : evidence.treeSha }}</code>
        </dd>
        <template v-if="evidence.baseNumber">
          <dt>对比基线</dt><dd><code :title="evidence.baseNumber">{{ shortDigest(evidence.baseNumber) }}</code></dd>
        </template>
      </dl>
      <details class="commit-reveal">
        <summary>查看完整提交树与变更</summary>
        <dl class="commit-facts">
          <dt>锁定版本</dt><dd>确认 #{{ evidence.confirmationSeq }}，快照 #{{ evidence.snapshotSeq }}</dd>
          <dt>快照摘要</dt><dd><code :title="evidence.snapshotHash">{{ shortDigest(evidence.snapshotHash) }}</code></dd>
          <dt>工作区摘要</dt><dd><code :title="evidence.workspaceDigest">{{ shortDigest(evidence.workspaceDigest) }}</code></dd>
          <dt>Git 提交 ID</dt><dd><code>{{ evidence.artifact.commitId }}</code></dd>
          <dt>Git 代码树摘要</dt><dd><code>{{ evidence.artifact.codeTreeSha }}</code></dd>
          <dt>提交包摘要</dt><dd><code :title="evidence.artifact.bundleDigest">{{ shortDigest(evidence.artifact.bundleDigest) }}</code></dd>
        </dl>
        <!-- ISS-06：改了哪些文件、跑了哪些命令。缺证据时如实写判不了，
             不拿空表冒充「没有改动」。 -->
        <dl class="commit-facts" data-testid="commit-command-list">
          <dt>执行命令</dt>
          <dd>
            <span v-if="evidence.artifact.commands?.length" class="commit-commands">
              <code v-for="command in evidence.artifact.commands" :key="command.stage + ':' + command.command"
                class="commit-command">{{ command.command }}</code>
            </span>
            <span v-else class="muted">判不了：本次提交没有回传命令清单。</span>
          </dd>
          <dt>worktree 基线</dt>
          <dd>
            <code v-if="evidence.artifact.worktreeBaseSha" :title="evidence.artifact.worktreeBaseSha">{{ shortDigest(evidence.artifact.worktreeBaseSha) }}</code>
            <span v-else class="muted">判不了：本次提交没有回传 worktree 基线。</span>
          </dd>
          <dt>测试结果摘要</dt>
          <dd>
            <code v-if="evidence.artifact.testLogDigest" :title="evidence.artifact.testLogDigest">{{ shortDigest(evidence.artifact.testLogDigest) }}</code>
            <span v-else class="muted">判不了：本次提交没有绑定测试日志。</span>
          </dd>
        </dl>
        <div class="commit-table">
          <table class="tb">
            <caption>锁定输入引用</caption>
            <thead><tr><th scope="col">输入</th><th scope="col">版本</th><th scope="col">来源序号</th><th scope="col">摘要</th></tr></thead>
            <tbody>
              <tr v-for="input in evidence.inputs" :key="input.kind">
                <td><code>{{ input.kind }}</code></td>
                <td>{{ input.version }}</td>
                <td>#{{ input.sourceSeq }}</td>
                <td><code>{{ input.digest }}</code></td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="commit-table">
          <table class="tb">
            <caption>完整文件树</caption>
            <thead><tr><th scope="col">路径</th><th scope="col">摘要</th></tr></thead>
            <tbody>
              <tr v-for="file in evidence.artifact.files" :key="file.path">
                <td><code>{{ file.path }}</code></td>
                <td><code>{{ file.digest }}</code></td>
              </tr>
            </tbody>
          </table>
        </div>
        <div class="commit-table">
          <p v-if="evidence.changeStatus === 'initial'" class="small muted">首次记录提交树，初始输入与文件均列为新增。</p>
          <table class="tb">
            <caption>提交变更</caption>
            <thead><tr><th scope="col">类型</th><th scope="col">文件或引用</th><th scope="col">变化</th></tr></thead>
            <tbody>
              <tr v-if="evidence.changeStatus === 'unknown'">
                <td colspan="3" class="muted"><span>判不了</span>。对比基线仅记录了提交包摘要。</td>
              </tr>
              <template v-else>
                <tr v-for="item in evidence.changes" :key="item.kind + ':' + item.name">
                  <td>{{ changeKinds[item.kind] }}</td>
                  <td><code>{{ item.name }}</code></td>
                  <td>{{ changeTypes[item.change] }}</td>
                </tr>
                <tr v-if="!evidence.changes?.length"><td colspan="3" class="muted">无变更。</td></tr>
              </template>
            </tbody>
          </table>
        </div>
      </details>
    </template>
  </section>
</template>

<style scoped>
.commit-evidence { margin: 12px 0; overflow-wrap: anywhere; }
.commit-evidence h6 { margin: 0; font-size: 13px; }
.commit-evidence:focus-visible, .commit-reveal > summary:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.commit-facts { display: grid; grid-template-columns: max-content minmax(0, 1fr); gap: 3px 10px; margin: 6px 0; }
.commit-facts dt { color: var(--tx-7); }
.commit-facts dd { margin: 0; }
.commit-reveal > summary { cursor: pointer; }
.commit-table { overflow-x: auto; margin: 8px 0; }
.commit-commands { display: flex; flex-direction: column; gap: 2px; }
.commit-command { white-space: normal; overflow-wrap: anywhere; }
.commit-table caption { text-align: start; font-weight: 600; }
</style>
