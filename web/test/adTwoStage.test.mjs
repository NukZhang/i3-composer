// 两段式 AD 流程展示层与交互逻辑单测（Gitee #IL5UIB）。
// 运行：node --test web/test/adTwoStage.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import {
  candidateBindText,
  designRunDetailRows,
  designRunModeMeta,
  designRunStartBody,
  pbcDesignInputChips,
  pbcDesignStageSteps,
  pbcDetailStartBody,
  upstreamDriftBanner,
} from '../src/adWorkbench.js';
import { layoutPbcArch } from '../src/adPbcArch.js';
import { pbcSequenceModel } from '../src/adSequence.js';

test('designRunModeMeta 与 designRunStartBody 支持 macro / full / pbc_detail 模式', () => {
  assert.equal(designRunModeMeta({ mode: 'macro' }).shortLabel, '宏观战略 A–B');
  assert.equal(designRunModeMeta({ mode: 'full' }).shortLabel, '全量 A–F');
  assert.equal(designRunModeMeta({ mode: 'pbc_detail' }).shortLabel, 'PBC 详细 C–F');
  assert.equal(designRunModeMeta(null).mode, '');

  assert.deepEqual(
    designRunStartBody({ currentBrdVersion: 'v0.1' }, { startBrdVersion: 'v0.1' }, { mode: 'macro' }),
    { brdVersion: 'v0.1', scope: 'system', mode: 'macro' },
  );
  assert.deepEqual(
    designRunStartBody({ currentBrdVersion: 'v0.1' }, { startBrdVersion: 'v0.1' }, { mode: 'full' }),
    { brdVersion: 'v0.1', scope: 'system', mode: 'full' },
  );
  assert.deepEqual(
    designRunStartBody(
      { brdVersion: 'v0.1', scope: 'system', mode: 'macro', stage: 'B' },
      { canResume: true, resumeStage: 'B' },
      { resume: true },
    ),
    { brdVersion: 'v0.1', scope: 'system', resumeFrom: 'B', mode: 'macro' },
  );

  const rows = designRunDetailRows({ status: 'done', statusText: '完成', mode: 'macro', modeLabel: '项目宏观 AD（A–B 拆解 PBC）' });
  const map = Object.fromEntries(rows.map((r) => [r.label, r.value]));
  assert.equal(map['设计模式'], '项目宏观 AD（A–B 拆解 PBC）');
});

test('candidateBindText 区分宏观无 AD 绑定、历史战略骨架与全量草稿绑定', () => {
  const newMacroText = candidateBindText({ unitName: '物联接入域', macroBound: true, adVersion: '', alreadyBound: false });
  assert.match(newMacroText, /物联接入域/);
  assert.match(newMacroText, /未生成 AD 草稿/);
  assert.match(newMacroText, /PRD \/ AT/);

  const repeatMacroText = candidateBindText({ unitName: '物联接入域', macroBound: true, adVersion: '', alreadyBound: true });
  assert.match(repeatMacroText, /已绑定交付单元/);
  assert.match(repeatMacroText, /物联接入域/);

  const legacyMacroText = candidateBindText({ unitName: '空间域', isMacroSkeleton: true, stageScope: 'macro_skeleton' });
  assert.match(legacyMacroText, /战略骨架/);
  assert.match(legacyMacroText, /空间域/);
  assert.match(legacyMacroText, /PRD \/ AT/);

  const fullText = candidateBindText({ unitName: '受理域', adVersion: '1.0.1', alreadyBound: false });
  assert.match(fullText, /已绑定并写入草稿/);
  assert.match(fullText, /AD 1\.0\.1/);
});

test('pbcDesignInputChips 准确展示上游宏观 AD / PRD / AT / 原型就绪状态', () => {
  const chips = pbcDesignInputChips({
    inputs: {
      macroAd: { ready: true, version: 'adrun-m1', label: '项目宏观 AD', optional: true },
      prd: { ready: false, label: '本 PBC PRD', optional: false },
      at: { ready: true, version: '1.0.2', label: '本 PBC AT', optional: true },
      proto: { ready: false, label: '本 PBC 原型', optional: true },
    },
  });
  assert.equal(chips.length, 4);
  const byKey = Object.fromEntries(chips.map((c) => [c.key, c]));
  assert.equal(byKey.macroAd.tone, 't-ok');
  assert.equal(byKey.prd.tone, 't-warn');
  assert.equal(byKey.prd.stateText, '待补');
  assert.equal(byKey.at.tone, 't-ok');
  assert.equal(byKey.at.stateText, '✓ v1.0.2');
  assert.equal(byKey.proto.tone, 't-gray');
  assert.equal(byKey.proto.stateText, '未上传（可选）');

  const chipsWithProto = pbcDesignInputChips({
    inputs: { proto: { ready: true, version: 'import#2', label: '本 PBC 原型', optional: true } },
  });
  const protoReady = chipsWithProto.find((c) => c.key === 'proto');
  assert.equal(protoReady.tone, 't-ok');
  assert.match(protoReady.stateText, /已纳入参考/);
});

test('pbcDesignStageSteps 与 pbcDetailStartBody 正确反映阶段进度与请求构造', () => {
  const steps = pbcDesignStageSteps({
    run: {
      status: 'running',
      stage: 'D',
      stages: [{ stage: 'C', state: 'finished' }],
    },
  });
  assert.equal(steps.length, 5);
  assert.equal(steps[0].state, 'done');
  assert.equal(steps[1].state, 'running');
  assert.equal(steps[2].state, 'running');
  assert.equal(steps[3].state, 'pending');
  assert.equal(steps[4].state, 'pending');

  const blockedSteps = pbcDesignStageSteps({
    run: { status: 'blocked', stage: 'E', stages: [{ stage: 'C', state: 'finished' }, { stage: 'D', state: 'finished' }, { stage: 'E', state: 'failed' }] },
  });
  assert.equal(blockedSteps[3].state, 'failed');

  assert.deepEqual(
    pbcDetailStartBody({ unitId: 'pbc-space', canResume: false }, { allowSkipPrd: true }),
    { scope: 'pbc:pbc-space', mode: 'pbc_detail', allowSkipPrd: true },
  );
  assert.deepEqual(
    pbcDetailStartBody({ unitId: 'pbc-space', canResume: true, resumeStage: 'D', run: { brdVersion: 'v0.1' } }, { resume: true }),
    { scope: 'pbc:pbc-space', mode: 'pbc_detail', resumeFrom: 'D', brdVersion: 'v0.1' },
  );
});

test('upstreamDriftBanner 正确展示上游 PRD / AT 漂移提示', () => {
  assert.equal(upstreamDriftBanner(null).stale, false);
  assert.equal(upstreamDriftBanner({ stale: false }).stale, false);
  const b = upstreamDriftBanner({
    stale: true,
    prdStale: true,
    atStale: true,
    reasons: ['PRD 已更新至 1.0.3（当前 AD 基于 1.0.1 生成）', 'AT 已更新至 1.0.2（当前 AD 基于 1.0.1 生成）'],
  });
  assert.equal(b.stale, true);
  assert.match(b.headline, /上游 PRD \/ AT 已更新/);
  assert.equal(b.reasons.length, 2);

  const protoOnly = upstreamDriftBanner({
    stale: true,
    protoStale: true,
    reasons: ['原型已更新至 import#3（当前 AD 基于 import#1 生成）'],
  });
  assert.equal(protoOnly.stale, true);
  assert.match(protoOnly.headline, /上游原型已更新/);
});

test('ADWorkbenchView 与 PBCADPanel 包含两段式 AD 关键交互入口', () => {
  const ovSrc = fs.readFileSync(new URL('../src/views/ADWorkbenchView.vue', import.meta.url), 'utf8');
  assert.match(ovSrc, /ad-design-brd-unconfirmed/);
  assert.match(ovSrc, /生成项目宏观 AD（拆解 PBC）/);
  assert.match(ovSrc, /ad-design-run-start-full/);
  assert.match(ovSrc, /ad-macro-next-step/);
  assert.match(ovSrc, /ad-overview-candidate-enter-pbc/);

  const pbcSrc = fs.readFileSync(new URL('../src/components/PBCADPanel.vue', import.meta.url), 'utf8');
  assert.match(pbcSrc, /pbc-ad-upstream-drift/);
  assert.match(pbcSrc, /pbc-ad-two-stage/);
  assert.match(pbcSrc, /pbc-ad-macro-boundary/);
  assert.match(pbcSrc, /pbc-ad-inputs/);
  assert.match(pbcSrc, /基于 PRD \/ AT 生成 PBC 详细 AD/);
  assert.match(pbcSrc, /pbc-ad-stage-progress/);

  const planSrc = fs.readFileSync(new URL('../src/views/PlanView.vue', import.meta.url), 'utf8');
  assert.match(planSrc, /plan-latest-version/);
  assert.match(planSrc, /待生成详细 AD/);
});

test('空态 macro_skeleton PBC 架构盒高度充足且空态文案不重叠（#IL5VF2）', () => {
  const layout = layoutPbcArch({
    pbc: { id: 'PBC-003', name: '维护与安全域' },
    services: [],
    resources: [],
    callers: [],
    externals: [],
    edges: [],
  });
  // .pbc-svc-empty top:52 + height:18 = 70；.pbc-res-empty bottom:12 + height:18 = 30，总高至少 110px 保留清晰间距
  assert.ok(layout.boundary.h >= 110, `空态边界高度不足：${layout.boundary.h}`);
});

test('域内时序长 API 路径动态扩展右边缘安全边距不裁剪（#IL5VF2）', () => {
  const longRef = 'POST /api/meter-readings/supplement/{supplementId}/review';
  const seq = {
    id: 'SEQ-01',
    name: '计量补录复核',
    messages: [
      { from: 'EXT-1', to: 'CMP-1', kind: 'sync', ref: 'POST /api/meter-readings/edge' },
      { from: 'ACT-1', to: 'CMP-1', kind: 'sync', ref: longRef },
    ],
  };
  const design = {
    actors: [{ id: 'EXT-1', name: '边缘网关' }, { id: 'ACT-1', name: '园区管理员' }],
    components: [{ id: 'CMP-1', name: '计量服务' }],
  };
  const model = pbcSequenceModel(seq, design, {});
  const lastMsg = model.messages[1];
  const mid = (lastMsg.x1 + lastMsg.x2) / 2;
  const approxHalf = Math.ceil((longRef.length + 2) * 6.8 / 2);
  assert.ok(mid + approxHalf <= model.width, `长路径右半段超宽被裁剪：mid+half=${mid + approxHalf} > width=${model.width}`);
  assert.ok(mid - approxHalf >= 0, `长路径左半段超宽被裁剪：mid-half=${mid - approxHalf}`);
});
