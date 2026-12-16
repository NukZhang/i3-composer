// AI 生成草稿展示层纯函数单测（Gitee #IL2RJF）。
// 运行：node --test web/test/aiDrafts.test.mjs
//
// 只钉口径，不起浏览器：
//   - 未确认 / 已确认 / 过期三种标记各有确定的文案与 tone；
//   - 过期文案原样用服务端的结论，页面不自己拿版本号猜；
//   - 「为什么不能生成」与接口的判据一致：模型未配、BRD 未确认、缺上游。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import {
  AI_DRAFT_SOURCE,
  aiDraftBlockedReason,
  aiDraftBody,
  aiDraftRow,
  isAIDraft,
  runText,
  staleText,
  versionTag,
} from '../src/aiDrafts.js';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

// 来源常量必须与 internal/domain/artifact.go 的 SourceAIDraft 一字不差：
// 前端按来源字符串过滤版本线，值错了就一个 AI 版本也标不出来。
test('来源常量与后端 SourceAIDraft 一致', () => {
  const go = fs.readFileSync(
    path.resolve(__dirname, '../../internal/domain/artifact.go'),
    'utf8',
  );
  const m = go.match(/SourceAIDraft\s*=\s*"([^"]+)"/);
  assert.ok(m, 'domain/artifact.go 里应有 SourceAIDraft');
  assert.equal(AI_DRAFT_SOURCE, m[1]);
});

test('版本线标记：未确认 / 已确认 / 已过期 / 已被覆盖', () => {
  const draft = { v: '1.0.2', t: 'at', source: AI_DRAFT_SOURCE, st: 'draft' };
  const tag = versionTag(draft, null);
  assert.equal(tag.text, 'AI 生成 · 未确认');
  assert.equal(tag.tone, 't-warn');

  const confirmed = versionTag(draft, { stale: false, confirmed: true });
  assert.equal(confirmed.text, 'AI 生成 · 已确认');
  assert.equal(confirmed.tone, 't-ok');

  const stale = versionTag(draft, { stale: true, confirmed: false, text: '基于 BRD v0.3，当前 v0.4，已过期 · 请重新生成' });
  assert.equal(stale.text, 'AI 生成 · 已过期');
  assert.equal(stale.tone, 't-err');
  // 过期原因放在 title 里，悬停能看到「基于哪一版、当前是哪一版」。
  assert.match(stale.title, /基于 BRD v0\.3，当前 v0\.4/);

  const superseded = versionTag({ ...draft, st: 'superseded' }, null);
  assert.equal(superseded.text, 'AI 生成 · 已被覆盖');
  assert.equal(superseded.tone, 't-gray');

  // 人工版本不挂 AI 标记。
  assert.equal(versionTag({ v: '1.0.1', source: '手动上传', st: 'accepted' }, null), null);
  assert.equal(isAIDraft({ source: '手动编辑' }), false);
});

test('过期文案原样用服务端结论，读不到就不显示', () => {
  assert.equal(staleText(null), '');
  assert.equal(staleText({ stale: false }), '');
  assert.equal(
    staleText({ stale: true, text: '基于 BRD v0.3，当前 v0.4，已过期 · 请重新生成' }),
    '基于 BRD v0.3，当前 v0.4，已过期 · 请重新生成',
  );
  // 服务端只给了 stale 没给 text：兜底一句，不编版本号。
  assert.equal(staleText({ stale: true }), '已过期 · 请重新生成');
});

test('aiDraftRow 只取对应制品的那一行', () => {
  const rows = [{ artifact: 'prd', stale: false }, { artifact: 'at', stale: true }];
  assert.equal(aiDraftRow(rows, 'at').stale, true);
  assert.equal(aiDraftRow(rows, 'ad'), null);
  assert.equal(aiDraftRow(null, 'prd'), null);
});

test('进度文案只显示服务端给的阶段，不造百分比', () => {
  assert.equal(runText(null), '');
  assert.equal(runText({ running: true }), '生成中…');
  assert.equal(runText({ running: true, stage: '模型正在生成PRD…' }), '模型正在生成PRD…');
  assert.equal(runText({ running: false, error: '调用模型失败：上游模型超时' }), '调用模型失败：上游模型超时');
  assert.ok(!/%/.test(runText({ running: true, stage: '模型正在生成PRD…' })));
});

test('不能生成的原因与接口判据一致', () => {
  const base = {
    signed: true,
    canWrite: true,
    stateReady: true,
    modelConfigured: true,
    artifact: 'prd',
    brd: 'v0.3',
    versions: { prd: [], ad: [], at: [] },
    running: false,
  };
  assert.equal(aiDraftBlockedReason(base), '');

  assert.match(aiDraftBlockedReason({ ...base, signed: false }), /未签会话/);
  assert.match(aiDraftBlockedReason({ ...base, canWrite: false }), /权限/);
  assert.match(aiDraftBlockedReason({ ...base, modelConfigured: false }), /未配置 AI 模型网关/);
  // 投影还没到：说「正在读取」，不能说「没配模型」。
  assert.match(aiDraftBlockedReason({ ...base, stateReady: false }), /正在读取/);
  assert.match(aiDraftBlockedReason({ ...base, brd: '' }), /已确认的 BRD/);
  assert.match(aiDraftBlockedReason({ ...base, running: true }), /正在生成/);

  // AD 需要已确认的 PRD；AT 还需要已确认的 AD。
  assert.match(aiDraftBlockedReason({ ...base, artifact: 'ad' }), /已确认的 PRD/);
  const prdAccepted = { prd: [{ v: '1.0.2', st: 'accepted' }], ad: [], at: [] };
  assert.equal(aiDraftBlockedReason({ ...base, artifact: 'ad', versions: prdAccepted }), '');
  assert.match(aiDraftBlockedReason({ ...base, artifact: 'at', versions: prdAccepted }), /已确认的 AD/);
  const adAccepted = { ...prdAccepted, ad: [{ v: '1.0.1', st: 'draft' }, { v: '1.0.0', st: 'accepted' }] };
  assert.equal(aiDraftBlockedReason({ ...base, artifact: 'at', versions: adAccepted }), '');
});

test('请求体只带已确认的输入版本', () => {
  const versions = {
    prd: [{ v: '1.0.1', st: 'accepted' }, { v: '1.0.2', st: 'draft' }],
    ad: [{ v: '1.0.0', st: 'accepted' }, { v: '1.0.1', st: 'accepted' }],
  };
  assert.deepEqual(aiDraftBody({ artifact: 'prd', confirmedBRD: 'v0.3', versions }), { brdVersion: 'v0.3' });
  assert.deepEqual(aiDraftBody({ artifact: 'ad', confirmedBRD: 'v0.3', versions }), {
    brdVersion: 'v0.3',
    prdVersion: '1.0.1',
  });
  // AT 带 AD 的最新 accepted 版本，不拿草稿顶替。
  assert.deepEqual(aiDraftBody({ artifact: 'at', confirmedBRD: 'v0.3', versions, note: ' 偏移动端 ' }), {
    brdVersion: 'v0.3',
    prdVersion: '1.0.1',
    adVersion: '1.0.1',
    note: '偏移动端',
  });
});

// 页面只调一个接口，路径写死成约定形状：改路径要同时改这里与 server.go 的路由。
test('页面调用的接口路径是约定的那一条', () => {
  const api = readSrc('api.js');
  assert.match(api, /aiDraftStart:/);
  assert.match(api, /'\/artifacts\/' \+ encodeURIComponent\(artifact\) \+ '\/ai-draft'/);
});
