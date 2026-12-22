// 发布编排展示层纯函数单测（Gitee #IL3GBO B14 / B15 / 环境差异）。
// 运行：node --test web/test/releaseDisplay.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  batchLiveDisplay,
  batchStatusDisplay,
  envHealthDisplay,
  envStatusDisplay,
} from '../src/releaseDisplay.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('B14：批次状态明确区分「当前生效」与「历史上线（已被替代）」', () => {
  const current = batchStatusDisplay({
    id: 'REL-20261222-02',
    status: 'active',
    currentForEnv: true,
  });
  assert.equal(current.text, '当前生效');
  assert.equal(current.cls, 't-ok');
  assert.equal(current.supersededText, '');

  const historical = batchStatusDisplay({
    id: 'REL-20261222-01',
    status: 'active',
    currentForEnv: false,
    supersededBy: 'REL-20261222-02',
  });
  assert.equal(historical.text, '历史上线');
  assert.equal(historical.cls, 't-gray');
  assert.equal(historical.supersededText, '已被 REL-20261222-02 替代');
  assert.match(historical.title, /REL-20261222-02/);

  // 兼容旧后端（未下发 currentForEnv 时默认按当前生效处理）。
  const legacy = batchStatusDisplay({ id: 'REL-OLD', status: 'active' });
  assert.equal(legacy.text, '当前生效');
  assert.equal(legacy.cls, 't-ok');

  assert.equal(batchStatusDisplay({ status: 'rolledback' }).text, '已回滚');
  assert.equal(batchStatusDisplay({ status: 'failed' }).text, '发布失败');
  assert.equal(batchStatusDisplay({ status: 'superseded', supersededBy: 'REL-2' }).supersededText, '已被 REL-2 替代');
});

test('B15：重启后进程已不在明确展示原因，不留在 success / 已发布', () => {
  const deadEnv = envHealthDisplay({
    env: 'SIT',
    status: 'active',
    health: 'dead',
    runtimeStatus: 'missing',
    reason: '进程已不在：当前服务未托管该部署进程（可能因应用重启后回收或进程已退出），请重新发布',
  });
  assert.equal(deadEnv.text, '进程已不在');
  assert.equal(deadEnv.cls, 't-err');
  assert.match(deadEnv.reason, /应用重启后回收/);

  assert.equal(
    envStatusDisplay({ status: 'active', health: 'dead', runtimeStatus: 'missing' }),
    '账本已发布 · 进程已不在',
  );
  assert.equal(envStatusDisplay({ status: 'active', health: 'ok', runtimeStatus: 'running' }), '当前生效');

  const missingBatch = batchLiveDisplay({
    status: 'active',
    units: [{ id: 'dev', url: 'http://127.0.0.1:50786', runtimeReason: '进程已不在：当前服务未托管该部署进程' }],
  }, false);
  assert.equal(missingBatch.show, true);
  assert.equal(missingBatch.text, '进程已不在');
  assert.equal(missingBatch.cls, 't-err');
  assert.match(missingBatch.title, /进程已不在/);

  const liveBatch = batchLiveDisplay({
    status: 'active',
    units: [{ id: 'dev', url: 'http://127.0.0.1:50786' }],
  }, true);
  assert.equal(liveBatch.show, true);
  assert.equal(liveBatch.text, '进程在线');
  assert.equal(liveBatch.cls, 't-ok');

  // 纯定义 Agent 批次无 URL，不显示进程标签。
  assert.equal(batchLiveDisplay({ status: 'active', units: [{ id: 'qa' }] }, false).show, false);
});

test('环境差异第 2 条：混合批次在线保留纯定义单元提示，纯 Agent 批次显判不了', () => {
  const mixed = envHealthDisplay({
    health: 'ok',
    reason: '可执行单元均在线（1 个）；另含 1 个纯定义单元无独立进程',
  });
  assert.equal(mixed.text, '在线');
  assert.equal(mixed.cls, 't-ok');
  assert.match(mixed.reason, /纯定义单元/);

  const agentOnly = envHealthDisplay({
    health: 'unknown',
    reason: '本批仅含 1 个纯定义单元（Agent），无独立进程可探活',
  });
  assert.equal(agentOnly.text, '判不了');
  assert.equal(agentOnly.cls, 't-gray');
  assert.match(agentOnly.reason, /纯定义单元/);
});

test('OrchView.vue 已接入 releaseDisplay 并渲染关键标记与原因', () => {
  const vue = readSrc('views/OrchView.vue');
  assert.match(vue, /from '\.\.\/releaseDisplay\.js'/);
  assert.match(vue, /data-testid="env-health-reason"/);
  assert.match(vue, /data-testid="batch-status"/);
  assert.match(vue, /data-testid="batch-superseded"/);
  assert.match(vue, /data-testid="batch-live"/);
});
