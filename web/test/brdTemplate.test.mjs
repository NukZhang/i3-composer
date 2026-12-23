// BRD 标准模板检查与缺失提醒展示层单测（Gitee #IL5685）。
// 运行：node --test web/test/brdTemplate.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  brdTemplateAlertItems,
  brdTemplateBadge,
  brdTemplateCountSummary,
  brdTemplateSectionLabel,
  brdTemplateSectionTone,
} from '../src/brdTemplate.js';

test('brdTemplateBadge 按完整度、必需缺项、推荐缺项与 PBC 锁定给出准确徽标', () => {
  assert.deepEqual(brdTemplateBadge(null), { text: '未检查', tone: 't-gray' });
  assert.deepEqual(
    brdTemplateBadge({ ready: false, missingRequired: ['业务角色', '业务场景'] }),
    { text: '缺少必需内容（2 项）', tone: 't-err' },
  );
  assert.deepEqual(
    brdTemplateBadge({ ready: true, complete: false, missingRecommended: ['外部系统与接入端'] }),
    { text: '建议补齐（缺 1 项推荐内容）', tone: 't-warn' },
  );
  assert.deepEqual(
    brdTemplateBadge({ ready: true, complete: true, pbcLocked: true }),
    { text: '模板完整 · 已锁定 PBC', tone: 't-ok' },
  );
  assert.deepEqual(
    brdTemplateBadge({ ready: true, complete: true, pbcLocked: false }),
    { text: '模板完整', tone: 't-ok' },
  );
});

test('brdTemplateAlertItems 列出缺失章节与非重复解析提醒并保留修复建议', () => {
  const report = {
    ready: false,
    complete: false,
    counts: { actors: 0, externalSystems: 0, pbcBoundaries: 0, requirements: 3, scenarios: 0, businessRules: 0, openQuestions: 0 },
    sections: [
      { key: 'actors', title: '业务角色', heading: '## 2. 业务角色', level: 'required', status: 'missing', message: '缺少标准章节', guidance: '补业务角色' },
      { key: 'externalSystems', title: '外部系统与接入端', heading: '## 3. 外部系统与接入端', level: 'recommended', status: 'missing', message: '缺少外部系统', guidance: '补外部系统' },
      { key: 'pbcBoundaries', title: 'PBC 边界（可选）', heading: '## 4. PBC 边界', level: 'optional', status: 'optional_missing', message: '未填写', guidance: '可锁定 PBC' },
      { key: 'requirements', title: '业务需求', heading: '## 5. 业务需求', level: 'required', status: 'ok', count: 3, message: '已识别 3 条' },
    ],
    issues: [
      { code: 'BRD_NO_ACTORS', severity: 'warn', path: 'actors', text: '重复项应过滤' },
      { code: 'BRD_ROLE_AMBIGUOUS', severity: 'confirm', path: 'sections[1].actors', text: '角色有歧义', hint: '拆成独立行' },
    ],
  };
  const alerts = brdTemplateAlertItems(report);
  assert.equal(alerts.length, 4); // 3 missing/optional sections + 1 BRD_ROLE_AMBIGUOUS (BRD_NO_ACTORS deduplicated)
  assert.equal(alerts[0].tone, 't-err');
  assert.equal(alerts[1].tone, 't-warn');
  assert.equal(alerts[2].tone, 't-gray');
  assert.equal(alerts[3].badge, 'BRD_ROLE_AMBIGUOUS');
  assert.equal(alerts[3].guidance, '拆成独立行');
  assert.equal(brdTemplateSectionTone(report.sections[0]), 't-err');
  assert.equal(brdTemplateSectionLabel(report.sections[3]), '已识别 3');
  assert.match(brdTemplateCountSummary(report), /需求 3/);
});
