// 基础包前端纯函数与模板/接受草稿/AT 实时解析徽标单测（Gitee #IL5X7M）。
// 运行：node --test web/test/planArtifact.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  acceptDraftDisabledReason,
  canShowAcceptDraft,
  summarizeATCheck,
  templateDownloadHref,
} from '../src/planArtifact.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('templateDownloadHref 正确拼出 brd / prd / at 下载地址', () => {
  assert.equal(templateDownloadHref('brd'), '/api/templates/brd');
  assert.equal(templateDownloadHref('brd', '智慧园区'), '/api/templates/brd?projectName=%E6%99%BA%E6%85%A7%E5%9B%AD%E5%8C%BA');
  assert.equal(templateDownloadHref('prd', '设备与物联域'), '/api/templates/prd?unitName=%E8%AE%BE%E5%A4%87%E4%B8%8E%E7%89%A9%E8%81%94%E5%9F%9F');
  assert.equal(templateDownloadHref('at'), '/api/templates/at');
  assert.equal(templateDownloadHref('ad'), '');
  assert.equal(templateDownloadHref('backlog'), '');
});

test('canShowAcceptDraft 仅在有权限、PRD/AT、非历史阅读且最新为草稿时显示', () => {
  const draft = { v: '1.0.1', st: 'draft' };
  const accepted = { v: '1.0.1', st: 'accepted' };

  assert.equal(canShowAcceptDraft({ signed: true, canWrite: true, artifact: 'prd', reading: '', latest: draft }), true);
  assert.equal(canShowAcceptDraft({ signed: true, canWrite: true, artifact: 'at', reading: '', latest: draft }), true);
  assert.equal(canShowAcceptDraft({ signed: true, canWrite: true, artifact: 'prd', reading: '', latest: accepted }), false);
  assert.equal(canShowAcceptDraft({ signed: true, canWrite: true, artifact: 'ad', reading: '', latest: draft }), false);
  assert.equal(canShowAcceptDraft({ signed: true, canWrite: true, artifact: 'prd', reading: '1.0.0', latest: draft }), false);
  assert.equal(canShowAcceptDraft({ signed: false, canWrite: true, artifact: 'prd', reading: '', latest: draft }), false);
  assert.equal(canShowAcceptDraft({ signed: true, canWrite: false, artifact: 'at', reading: '', latest: draft }), false);
  assert.equal(canShowAcceptDraft({ signed: true, canWrite: true, artifact: 'prd', reading: '', latest: {} }), false);

  assert.equal(acceptDraftDisabledReason({ dirty: false, accepting: false }), '');
  assert.match(acceptDraftDisabledReason({ dirty: true, accepting: false }), /保存草稿/);
  assert.match(acceptDraftDisabledReason({ dirty: false, accepting: true }), /正在接受/);
  assert.match(acceptDraftDisabledReason({ dirty: false, accepting: false, artifact: 'at', prdAccepted: false }), /已接受的 PRD/);
  assert.equal(acceptDraftDisabledReason({ dirty: false, accepting: false, artifact: 'at', prdAccepted: true }), '');
});

test('summarizeATCheck 精准展示通过条数与阻断原因', () => {
  const ok = summarizeATCheck({
    ready: true,
    format: 'gwt_paragraphs',
    counts: { checks: 23 },
    issues: [],
  });
  assert.equal(ok.state, 'ok');
  assert.equal(ok.tone, 't-ok');
  assert.equal(ok.text, '✓ 已识别 23 条可用验收用例');
  assert.equal(ok.blockingCount, 0);

  const blocked = summarizeATCheck({
    ready: false,
    format: 'none',
    counts: { checks: 0 },
    issues: [
      {
        severity: 'block',
        code: 'AT_INCOMPLETE_GWT',
        path: 'line:12',
        text: '第 12 行的用例 AT-03 缺少 Then；任意一条缺项会导致整份 AT 解析返回 0 条',
        hint: '在该用例下补全非空的 Given / When / Then 三要素',
      },
    ],
  });
  assert.equal(blocked.state, 'blocked');
  assert.equal(blocked.tone, 't-err');
  assert.equal(blocked.blockingCount, 1);
  assert.match(blocked.text, /⚠ 验收解析未通过：共 1 项阻断/);
  assert.match(blocked.text, /第 12 行的用例 AT-03 缺少 Then/);
});

test('页面源码锚点：BRDView / PlanView / McpAccess 均接线到位', () => {
  const brdVue = readSrc('views/BRDView.vue');
  assert.match(brdVue, /data-testid="brd-download-template"/);
  assert.match(brdVue, /下载模板/);

  const brdApi = readSrc('brd-api.js');
  assert.match(brdApi, /\/api\/templates\/brd/);

  const planVue = readSrc('views/PlanView.vue');
  assert.match(planVue, /data-testid="plan-download-template"/);
  assert.match(planVue, /data-testid="plan-accept-draft"/);
  assert.match(planVue, /接受此草稿/);
  assert.match(planVue, /data-testid="plan-accept-error"/);
  assert.match(planVue, /data-testid="at-check-bar"/);
  assert.match(planVue, /data-testid="at-check-badge"/);
  assert.match(planVue, /data-testid="at-check-details"/);

  const mcpVue = readSrc('components/McpAccess.vue');
  assert.match(mcpVue, /data-mcp-download-skills/);
  assert.match(mcpVue, /\/api\/integrations\/mcp\/skills\.zip/);
  assert.match(mcpVue, /下载 Skill 套件/);
});
