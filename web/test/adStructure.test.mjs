// AD 结构化展示层纯函数单测（Gitee #IL2RJA）。
// 运行：node --test web/test/adStructure.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  authorityMeta,
  conflictText,
  countsText,
  dependencyState,
  directionText,
  issuesOf,
  methodBadge,
  structureTitle,
} from '../src/adStructure.js';

test('以谁为准：结构已确认才以结构为准，未确认时回退 Markdown 并带原因', () => {
  const structure = authorityMeta({
    authority: 'structure',
    authorityText: '以结构化契约为准',
    reason: 'AD 1.0.4 的结构由 PO 于 12-16 10:00 确认，代码生成读这一份',
  });
  assert.equal(structure.authority, 'structure');
  assert.equal(structure.tone, 't-ok');
  assert.match(structure.text, /结构化契约/);
  // 结论 tag 只说以谁为准，确认人与时间在下面一行，不重复一遍。
  assert.equal(structure.detail, 'AD 1.0.4 的结构由 PO 于 12-16 10:00 确认，代码生成读这一份');

  const fallback = authorityMeta({
    authority: 'markdown',
    authorityText: '以 Markdown 为准',
    reason: '结构化区块未确认（抽取只是预填），按 Markdown 正文生成',
  });
  assert.equal(fallback.authority, 'markdown');
  assert.equal(fallback.tone, 't-warn');
  assert.match(fallback.text, /Markdown/);
  // 回退原因要能被页面读到，不能只剩一句「以 Markdown 为准」。
  assert.match(fallback.detail, /未确认/);

  const unknown = authorityMeta(null);
  assert.equal(unknown.authority, 'unknown');
  assert.match(unknown.text, /判不了/);
});

test('计数：五块一行说清，没有结构时判不了而不是显示 0', () => {
  assert.equal(
    countsText({ components: 2, apis: 3, events: 1, entities: 4, dependencies: 2 }),
    '组件 2 · 接口 3 · 事件 1 · 实体 4 · 依赖 2',
  );
  assert.equal(countsText(null), '判不了');
});

test('校验结论分阻断与提示两组，阻断在前', () => {
  const { blocking, warnings } = issuesOf([
    { block: false, where: '组件', text: '组件 收费服务 没有写职责' },
    { block: true, where: '接口', text: '接口 GET /api/fees 重复登记' },
  ]);
  assert.equal(blocking.length, 1);
  assert.match(blocking[0].text, /重复登记/);
  assert.equal(warnings.length, 1);
  assert.deepEqual(issuesOf(null), { blocking: [], warnings: [] });
});

test('依赖核对三态：判不了 / 对不上 / 已对上', () => {
  const unknown = dependencyState(null);
  assert.equal(unknown.state, 'unknown');
  assert.match(unknown.text, /判不了/);

  const none = dependencyState({ known: false, issues: [] });
  assert.equal(none.state, 'unknown');

  const warn = dependencyState({
    known: true,
    checked: 1,
    issues: [{ where: '依赖', text: 'bpb：蓝图里没有登记 GET /api/bpb/things，这条依赖对不上' }],
  });
  assert.equal(warn.state, 'warn');
  assert.equal(warn.tone, 't-warn');
  assert.match(warn.text, /1 条依赖在蓝图上对不上/);
  assert.match(warn.detail, /bpb/);

  const ok = dependencyState({ known: true, checked: 2, issues: [] });
  assert.equal(ok.state, 'ok');
  assert.equal(ok.tone, 't-ok');
  assert.match(ok.text, /已对上 2 个/);
});

test('冲突提示：Markdown 与结构不一致逐条列出，不合并成一句', () => {
  const lines = conflictText([
    { kind: 'api', ref: 'DELETE /api/fees/{id}', text: '接口 DELETE /api/fees/{id} 只在 Markdown 里，结构化契约没有收录' },
    { kind: 'event', ref: 'pub fee.bill.created', text: '事件 pub fee.bill.created 只在结构化契约里，Markdown 没有声明' },
  ]);
  assert.equal(lines.length, 2);
  assert.match(lines[0], /^接口 /);
  assert.match(lines[0], /只在 Markdown 里/);
  assert.match(lines[1], /^事件 /);
  assert.deepEqual(conflictText(null), []);
});

test('标题说清「哪一版、什么状态」，方法与时机的文案与蓝图同一套', () => {
  assert.equal(structureTitle('1.0.4', { authority: 'structure' }), 'AD 1.0.4 · 结构已确认');
  assert.match(structureTitle('1.0.5', { authority: 'markdown', draft: {} }), /结构未确认/);
  assert.match(structureTitle('1.0.1', { authority: 'markdown' }), /没有结构化区块/);
  assert.match(structureTitle('1.0.1', null), /判不了/);
  assert.equal(methodBadge('get'), 'GET');
  assert.equal(directionText('sub'), '订阅');
  assert.equal(directionText('pub'), '发布');
});
// 追溯链（Gitee #IL2RJB）：代码版本 ← 契约版本 ← AD 版本。
test('契约追溯链：有引用才说用了契约，没引用不冒充', async () => {
  const { dddLayerMeta } = await import('../src/adStructure.js');
  const used = dddLayerMeta({ t: 'ad', v: '1.0.4', by: 'PO', at: '12-16 10:00' });
  assert.equal(used.used, true);
  assert.equal(used.tone, 't-ok');
  assert.match(used.text, /1\.0\.4/);
  assert.match(used.detail, /代码 ← 契约/);
  assert.match(used.detail, /PO/);

  const fallback = dddLayerMeta(null);
  assert.equal(fallback.used, false);
  assert.equal(fallback.tone, 't-warn');
  assert.match(fallback.detail, /AD 正文/);
  assert.doesNotMatch(fallback.text, /已使用/);

  const unknown = dddLayerMeta({});
  assert.equal(unknown.used, false);
  assert.equal(unknown.text, '判不了');
});
