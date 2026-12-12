// conversationComposer 单测（Gitee #IL2D3O / #IL2D3K / #IL2D3L）。
// 运行：node --test web/test/conversationComposer.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import {
  ATTACHMENT_LIMITS, ATTACHMENT_ACCEPT, addAttachment, attachmentKind, attachmentPayload,
  classifyAttachment, humanBytes, mergeSpeechFinal, mimeFor, modelStorageKey, recallModel,
  rememberModel, removeAttachment, resolveModel, speechErrorText, speechRecognitionCtor,
} from '../src/conversationComposer.js';

test('附件类型判定与后端同口径：扩展名与 mime 都要对得上', () => {
  assert.equal(attachmentKind('BRD.md', 'text/markdown'), 'markdown');
  assert.equal(attachmentKind('notes.txt', 'text/plain'), 'text');
  assert.equal(attachmentKind('limits.json', 'application/json'), 'json');
  // 改了扩展名的二进制、HTML、图片一律不收。
  assert.equal(attachmentKind('logo.png', 'image/png'), '');
  assert.equal(attachmentKind('index.html', 'text/html'), '');
  assert.equal(attachmentKind('BRD.exe', 'text/markdown'), '');
  // 浏览器对 .md 常给空 type，按扩展名补 mime。
  assert.equal(mimeFor('BRD.md', ''), 'text/markdown');
  assert.equal(mimeFor('a.json', 'text/plain'), 'application/json');
  assert.equal(ATTACHMENT_ACCEPT.includes('.json'), true);
});

test('humanBytes 与后端同一格式（B / KiB / MiB）', () => {
  assert.equal(humanBytes(74), '74 B');
  assert.equal(humanBytes(1024), '1.0 KiB');
  assert.equal(humanBytes(2 * 1024 * 1024), '2.0 MiB');
  assert.equal(humanBytes(-1), '');
});

test('附件 chip：添加、去重、移除与超限文案逐条对应', () => {
  const file = { name: 'BRD.md', mime: 'text/markdown', size: 74, text: '# BRD' };
  let added = addAttachment([], file);
  assert.equal(added.error, '');
  assert.equal(added.list.length, 1);
  assert.equal(added.list[0].kind, 'markdown');
  // 正文随 chip 保存：发送时不再读文件，避免异步读回空串。
  assert.equal(added.list[0].text, '# BRD');
  assert.deepEqual(attachmentPayload(added.list), [{ name: 'BRD.md', mime: 'text/markdown', text: '# BRD' }]);

  const again = addAttachment(added.list, file);
  assert.equal(again.list.length, 1);
  assert.equal(again.error, '已添加过 BRD.md');

  added.list = removeAttachment(added.list, 'BRD.md');
  assert.equal(added.list.length, 0);

  const big = classifyAttachment({ name: 'big.md', size: ATTACHMENT_LIMITS.perFile + 1 });
  assert.equal(big.ok, false);
  assert.match(big.reason, /超过单份 512 KiB/);

  const html = classifyAttachment({ name: 'page.html', mime: 'text/html', size: 10 });
  assert.equal(html.ok, false);
  assert.match(html.reason, /只接受/);

  const existing = Array.from({ length: ATTACHMENT_LIMITS.count }, (_, i) => ({
    name: `f${i}.md`, mime: 'text/markdown', size: 1, text: '',
  }));
  const ninth = classifyAttachment({ name: 'x.md', size: 1 }, existing);
  assert.equal(ninth.ok, false);
  assert.match(ninth.reason, /最多 8 份/);

  const heavy = Array.from({ length: 4 }, (_, i) => ({
    name: `h${i}.md`, mime: 'text/markdown', size: ATTACHMENT_LIMITS.perFile, text: '',
  }));
  const over = classifyAttachment({ name: 'extra.md', size: 10 }, heavy);
  assert.equal(over.ok, false);
  assert.match(over.reason, /合计超过 2 MiB/);

  // 提交形状与请求体一致：只带 name / mime / text。
  assert.deepEqual(attachmentPayload(added.list.concat([
    { name: 'BRD.md', mime: 'text/markdown', kind: 'markdown', size: 5, text: '# hi' },
  ])), [{ name: 'BRD.md', mime: 'text/markdown', text: '# hi' }]);
});

test('模型选择：按会话持久化，切换后各自恢复，不在白名单回默认', () => {
  const storage = new Map();
  const fake = {
    getItem: (k) => storage.get(k) ?? null,
    setItem: (k, v) => storage.set(k, v),
    removeItem: (k) => storage.delete(k),
  };
  const catalog = { default: 'model-a', models: ['model-a', 'model-b'], source: 'env' };
  rememberModel(fake, 'S1', 'model-b');
  rememberModel(fake, 'S2', 'model-a');
  assert.equal(recallModel(fake, 'S1'), 'model-b');
  assert.equal(recallModel(fake, 'S2'), 'model-a');
  assert.equal(modelStorageKey('S1'), 'i3.session.model.S1');
  assert.equal(resolveModel(recallModel(fake, 'S1'), catalog), 'model-b');
  // 名单外的残留值不生效，回落默认模型。
  assert.equal(resolveModel('model-x', catalog), 'model-a');
  // 未配置白名单时只有默认模型。
  assert.equal(resolveModel('model-b', { default: 'model-a', models: ['model-a'], source: 'default' }), 'model-a');
  rememberModel(fake, 'S1', '');
  assert.equal(recallModel(fake, 'S1'), '');
});

test('语音输入：不支持时构造器为空，错误码翻成中文原因，final 结果保留原草稿', () => {
  assert.equal(speechRecognitionCtor({}), null);
  assert.equal(speechRecognitionCtor({ SpeechRecognition: function R() {} })?.name, 'R');
  assert.equal(speechRecognitionCtor({ webkitSpeechRecognition: function W() {} })?.name, 'W');

  assert.match(speechErrorText('not-allowed'), /麦克风权限/);
  assert.match(speechErrorText('audio-capture'), /麦克风/);
  assert.match(speechErrorText('network'), /网络/);
  assert.doesNotMatch(speechErrorText('weird-code'), /weird-code/);

  assert.equal(mergeSpeechFinal('', '你好'), '你好');
  assert.equal(mergeSpeechFinal('已有文字', '继续'), '已有文字继续');
  assert.equal(mergeSpeechFinal('hello', 'world'), 'hello world');
  assert.equal(mergeSpeechFinal('hello ', 'world'), 'hello world');
  assert.equal(mergeSpeechFinal('草稿', '   '), '草稿');
});
