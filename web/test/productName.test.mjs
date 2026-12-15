// 产品更名的展示层断言（Gitee #IL2RJI）。
// 运行：node --test web/test/productName.test.mjs
//
// 这组用例只钉口径，不启浏览器：
//   - 页面标题与顶栏品牌必须是「锦程（智能应用工厂）」，旧名「i3 构建工作台」不得再出现；
//   - 只改人说得出的话，不改机器认得的名字（模块路径 / 二进制 / Cookie / 分支前缀），
//     所以这里反过来断言代码标识仍然保留，防止有人在本轮顺手把契约也改了；
//   - 界面用词与 docs/glossary.md 一致，避免术语表写完界面又是另一套。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');
const readRepo = (rel) => fs.readFileSync(path.resolve(__dirname, '../../', rel), 'utf8');

// 旧产品名：只允许出现在文档的「用词禁区」说明里，界面源码一处都不留。
const OLD_NAME = 'i3 构建工作台';

test('页面标题包含「锦程」，不再包含旧名', () => {
  const html = readRepo('web/index.html');
  const title = (html.match(/<title>([^<]*)<\/title>/) || [])[1] || '';
  assert.match(title, /锦程/);
  assert.doesNotMatch(title, /i3 构建工作台|交付治理/);
});

test('顶栏品牌写「锦程 · 智能应用工厂」，logo 不再用 i3 字样', () => {
  const app = readSrc('App.vue');
  assert.match(app, /<span class="logo">锦<\/span>/);
  assert.match(app, /<span>锦程<small>智能应用工厂/);
  assert.doesNotMatch(app, /构建工作台/);
});

test('对话工作台的标签页标题也带产品名', () => {
  const workspace = readSrc('views/ConversationWorkspace.vue');
  assert.match(workspace, /document\.title = '锦程 · 对话工作台'/);
  assert.doesNotMatch(workspace, /i3 对话工作台/);
  // 页头 logo 与交付台同一口径，不退回内部代号。
  assert.match(workspace, /<span class="logo" aria-hidden="true">锦<\/span>/);
});

test('web/src 与 web/index.html 里不再残留旧产品名', () => {
  const files = ['index.html'];
  const walk = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      const full = path.join(dir, entry.name);
      if (entry.isDirectory()) walk(full);
      else if (/\.(vue|js)$/.test(entry.name)) files.push(path.relative(path.resolve(__dirname, '../src'), full));
    }
  };
  walk(path.resolve(__dirname, '../src'));
  const hits = files.filter((rel) => {
    const text = rel === 'index.html' ? readRepo('web/index.html') : readSrc(rel);
    return text.includes(OLD_NAME);
  });
  assert.deepEqual(hits, [], '仍有旧产品名：' + hits.join(', '));
});

test('界面用词与术语表一致（术语表存在且界面沿用它给出的词）', () => {
  const glossary = readRepo('docs/glossary.md');
  for (const term of ['锦程', '智能应用工厂', '交付单元', 'Blueprint', 'Backlog', 'Verify']) {
    assert.match(glossary, new RegExp(term), '术语表缺词：' + term);
  }
  // 「蓝图」模块名与 Backlog 页签名直接引用术语表里的写法，不另造近义词。
  // 蓝图自 #IL2RJ5 起是可用视图（不再是 grayModule 的占位），但模块名与入口位置不变。
  const app = readSrc('App.vue');
  assert.match(app, /S\.view = 'blueprint'[^>]*>蓝图</);
  assert.match(readSrc('components/Sidebar.vue'), /go\('blueprint'\)[\s\S]*?蓝图/);
  assert.match(readSrc('views/BuildView.vue'), /label: 'Backlog'/);
  assert.match(readSrc('components/Sidebar.vue'), /\['verify', '验证'/);
});

test('代码标识本轮不改：模块路径、二进制、Cookie、交付分支前缀仍在', () => {
  assert.match(readRepo('go.mod'), /^module github\.com\/zhangkun\/i3-composer$/m);
  assert.match(readRepo('README.md'), /go build -o .*\.\/cmd\/i3-composer/);
  assert.match(readRepo('internal/bff/session.go'), /sessionCookie = "i3_sess"/);
  assert.match(readSrc('storyDag.js'), /i3\/story\//);
});