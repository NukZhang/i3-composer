// 多选项决策卡（Gitee #IL41ZX）的前端不变量。
// 运行：node --test web/test/decisionOptions.test.mjs
//
// 两件事分开钉：
//   - decision.js 的纯函数：老卡（无 options）行为一字不变，有卡时按 key 定位、按选中项拼请求体；
//   - ConversationDecisions.vue 的模板：有选项时按选项渲染 N 个按钮，没有时两个老 testid 仍在。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { decisionChanges, decisionOptions, optionTestId, resolvePayload } from '../src/decision.js';

// decision.js 在模块加载时开了一个 BroadcastChannel（页签间广播重读信号）。
// node --test 的进程会因为这个打开的通道一直活着，测试跑完也不退出；
// 这里在收尾时关掉它，免得整个套件被一个测试文件吊住。
test.after(() => decisionChanges?.close());

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

const ENVS = [
  { key: 'sit', label: 'SIT' },
  { key: 'uat', label: 'UAT' },
  { key: 'staging', label: '预发' },
  { key: 'prod', label: '生产', description: '正式环境' },
];

test('老账本没有 options：读出来是空列表，不报错也不编选项', () => {
  assert.deepEqual(decisionOptions({ id: 'D-1', question: '能不能打 tag' }), []);
  assert.deepEqual(decisionOptions({ id: 'D-1', options: null }), []);
  assert.deepEqual(decisionOptions(null), []);
});

test('有选项：按卡上的顺序原样给出，缺 key 的项被滤掉（不给没有标识的按钮）', () => {
  assert.deepEqual(decisionOptions({ options: ENVS }).map((o) => o.key), ['sit', 'uat', 'staging', 'prod']);
  assert.deepEqual(decisionOptions({ options: [...ENVS, { label: '没有 key' }] }).length, ENVS.length);
});

test('选项按钮按 optionKey 定位，不按按钮顺序', () => {
  assert.equal(optionTestId('sit'), 'decision-option-sit');
  assert.equal(optionTestId('prod'), 'decision-option-prod');
});

test('拍板请求体：选了才带 optionKey，驳回与老卡都不带', () => {
  // 有选项并选中：批准 + key。
  assert.deepEqual(resolvePayload({ options: ENVS }, 'approved', '发生产', 'prod'),
    { resolution: 'approved', reason: '发生产', optionKey: 'prod' });
  // 有选项但驳回：不带 key（后端明确拒绝「驳回却带键」）。
  assert.deepEqual(resolvePayload({ options: ENVS }, 'rejected', '都不要', ''),
    { resolution: 'rejected', reason: '都不要' });
  // 老卡：请求体与升级前逐字段一致，不多一个空 optionKey。
  assert.deepEqual(resolvePayload({ id: 'D-1' }, 'approved', '批准'),
    { resolution: 'approved', reason: '批准' });
});

test('决策卡：有选项时按选项渲染 N 个按钮，没有时两个老 testid 原样保留', () => {
  const vue = readSrc('components/ConversationDecisions.vue');
  // 选项按钮由 v-for 生成，testid 走 optionTestId(option.key)。
  assert.match(vue, /v-for="option in decisionOptions\(decision\)"/);
  assert.match(vue, /:data-testid="optionTestId\(option\.key\)"/);
  // 老的两个 testid 仍在，且「批准」按钮只在没有选项时出现。
  assert.match(vue, /data-testid="decision-approve-btn"/);
  assert.match(vue, /data-testid="decision-reject-btn"/);
  assert.match(vue, /v-if="!hasOptions\(decision\)"[\s\S]{0,200}data-testid="decision-approve-btn"/);
  // 提交时把选中的 key 送出去。
  assert.match(vue, /resolve\(decision, 'approved', option\.key\)/);
});
