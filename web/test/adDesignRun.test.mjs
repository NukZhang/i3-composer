// 分阶段设计运行状态与候选 PBC 绑定展示层单测（Gitee #IL4IIE）。
// 运行：node --test web/test/adDesignRun.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  candidateBindBody,
  candidateBindText,
  designRunActions,
  designRunDetailRows,
  designRunStageLabel,
  designRunStages,
  designRunStartBody,
  designRunStatus,
  overviewCandidateOf,
  overviewCandidates,
  sourceText,
} from '../src/adWorkbench.js';
import { sourceNote } from '../src/adDesign.js';

test('designRunStatus 区分未开始/运行中/阻塞/完成', () => {
  assert.deepEqual(designRunStatus(null), { status: 'not_started', label: '未开始', tone: 't-gray', stage: '', stageText: '' });
  assert.equal(designRunStatus({ status: 'running', statusText: '运行中' }).tone, 't-info');
  const blocked = designRunStatus({ status: 'blocked', statusText: '阻塞', stage: 'B', stageText: '阶段 B · 业务本体与 DDD 战略模型' });
  assert.equal(blocked.label, '阻塞');
  assert.equal(blocked.tone, 't-warn');
  assert.equal(blocked.stageText, '阶段 B · 业务本体与 DDD 战略模型');
  assert.equal(designRunStatus({ status: 'done', statusText: '完成' }).tone, 't-ok');
});

test('designRunStages 与 designRunDetailRows 展示阶段、时间、诊断与脱敏后的摘要', () => {
  const run = {
    status: 'blocked', statusText: '阻塞', stage: 'B', stageText: '阶段 B · 业务本体与 DDD 战略模型',
    brdVersion: 'v0.1', brdDigest: 'sha256:0123456789abcdef0123456789abcdef',
    currentBrdVersion: 'v0.1', currentBrdDigest: 'sha256:0123456789abcdef0123456789abcdef',
    errorSummary: 'DESIGN_MODEL_FAILED：阶段 B 调用模型失败：HTTP 524',
    suggestion: '阶段 B 调用模型失败，已完成的阶段产物仍保留。确认模型网关可用后使用「从阶段 B 继续」。',
    startedAt: '12-20 10:00',
    stages: [
      { stage: 'A', label: 'BRD 归一', state: 'finished', stateText: '已完成', at: '12-20 10:00', issues: [] },
      { stage: 'B', label: '业务本体与 DDD 战略模型', state: 'failed', stateText: '失败', at: '12-20 10:01',
        detail: '调用模型失败', model: 'stub-model', tokens: 0, issueCount: 1,
        issues: [{ code: 'DESIGN_MODEL_FAILED', severity: 'block', text: 'HTTP 524' }] },
    ],
  };
  const stages = designRunStages(run);
  assert.equal(stages.length, 2);
  assert.equal(stages[0].stateText, '已完成');
  assert.equal(stages[1].key.startsWith('B-'), true);
  assert.equal(stages[1].issues[0].code, 'DESIGN_MODEL_FAILED');
  assert.equal(designRunStageLabel('B'), '业务本体与 DDD 战略模型');
  assert.equal(designRunStageLabel('Z'), '阶段 Z');

  const rows = designRunDetailRows(run);
  const map = Object.fromEntries(rows.map((r) => [r.label, r.value]));
  assert.equal(map['运行状态'], '阻塞');
  assert.match(map['关联 BRD 版本'], /v0\.1/);
  assert.match(map['关联 BRD 版本'], /sha256:0123456789ab…/);
  assert.match(map['错误摘要'], /HTTP 524/);
  assert.match(map['可操作建议'], /从阶段 B 继续/);
  assert.equal(designRunDetailRows(null).length, 0);
  assert.equal(designRunDetailRows({ status: 'not_started', statusText: '未开始' })[0].value, '未开始');
});

test('designRunActions 与 designRunStartBody 按服务端结论构造发起/续跑请求', () => {
  const out = {
    actions: { writable: true, canResume: true, resumeStage: 'B', canStart: false, startBrdVersion: 'v0.2',
      reason: { start: '运行停在阶段 B，请从失败阶段继续' } },
  };
  const a = designRunActions(out);
  assert.equal(a.canResume, true);
  assert.equal(a.resumeStage, 'B');
  assert.equal(a.reason.start, '运行停在阶段 B，请从失败阶段继续');
  const run = { brdVersion: 'v0.1', scope: 'system', stage: 'B' };
  assert.deepEqual(designRunStartBody(run, a, { resume: true }), {
    brdVersion: 'v0.1', scope: 'system', resumeFrom: 'B',
  });
  assert.deepEqual(designRunStartBody(run, a, { resume: false }), {
    brdVersion: 'v0.2', scope: 'system',
  });
  const d = designRunActions({});
  assert.deepEqual(d, { writable: false, canStart: false, canResume: false, canCancel: false,
    resumeStage: '', startBrdVersion: '', reason: {} });
});

test('候选 PBC 预览与显式绑定：只读来源、绑定体带 confirm，不覆盖绑定信息', () => {
  const out = { candidates: [
    { key: 'PBC-001', pbcId: 'PBC-001', pbcName: '受理', runId: 'adrun-1', canBind: true, bound: false, unitId: 'u-old' },
    { key: 'PBC-002', pbcId: 'PBC-002', pbcName: '结算', runId: 'adrun-1', canBind: false, bound: true, unitId: 'u-bound' },
  ] };
  assert.equal(overviewCandidates(out).length, 2);
  const cand = overviewCandidateOf(out, { key: 'PBC-001', id: 'PBC-001' });
  assert.equal(cand.pbcName, '受理');
  assert.equal(overviewCandidateOf(out, { key: 'nope', id: 'nope' }), null);
  assert.deepEqual(candidateBindBody(cand), {
    runId: 'adrun-1', pbcId: 'PBC-001', confirm: true, unitId: 'u-old',
  });
  assert.equal(candidateBindBody(cand).confirm, true);
  const bound = overviewCandidateOf(out, { key: 'PBC-002', id: 'PBC-002' });
  assert.equal(candidateBindBody(bound).unitId, undefined);
  assert.match(candidateBindText({ unitName: '受理', adVersion: '1.0.1', alreadyBound: false }), /已绑定并写入草稿： 受理/);
  assert.match(candidateBindText({ unitName: '受理', adVersion: '1.0.1', alreadyBound: true }), /已绑定到 受理/);
  assert.equal(sourceText('design_draft'), '分阶段设计快照（只读草案）');
});

test('sourceNote 把候选预览标成设计草案只读', () => {
  const note = sourceNote({ source: 'design_draft' });
  assert.equal(note.text, '设计草案（只读）');
  assert.equal(note.readOnly, true);
  assert.equal(note.confirmed, false);
  assert.match(note.detail, /绑定/);
});

test('确定性复用信息与 forceRegenerate 请求体构造', () => {
  const rows = designRunDetailRows({
    status: 'done', statusText: '完成',
    inputFingerprint: 'sha256:abcdef0123456789abcdef',
    reusedFromRunId: 'adrun-prev123',
    deterministicReuse: true,
  });
  const map = Object.fromEntries(rows.map((r) => [r.label, r.value]));
  assert.match(map['输入指纹'], /sha256:abcdef012345…/);
  assert.match(map['复用来源'], /确定性复用自 adrun-prev123/);

  const body = designRunStartBody({ currentBrdVersion: 'v0.2' }, { startBrdVersion: 'v0.2' }, { forceRegenerate: true });
  assert.deepEqual(body, { brdVersion: 'v0.2', scope: 'system', forceRegenerate: true });
});
