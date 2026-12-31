// 产品更名的展示层断言（Gitee #IL2RJI）。
// 运行：node --test web/test/productName.test.mjs
//
// 这组用例只钉口径，不启浏览器：
//   - 页面标题与顶栏品牌必须是「Ginloop（智能应用工厂）」，旧名「i3 构建工作台」与「锦程」不得再出现在品牌区；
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

test('页面标题包含「Ginloop」，不再包含旧名', () => {
  const html = readRepo('web/index.html');
  const title = (html.match(/<title>([^<]*)<\/title>/) || [])[1] || '';
  assert.match(title, /Ginloop/);
  assert.doesNotMatch(title, /i3 构建工作台|交付治理|锦程/);
});

test('顶栏品牌写「Ginloop · 智能应用工厂」，logo 使用 G 徽标', () => {
  const app = readSrc('App.vue');
  assert.match(app, /<span class="logo" aria-hidden="true">G<\/span>/);
  assert.match(app, /<span>Ginloop<small>智能应用工厂/);
  assert.doesNotMatch(app, /构建工作台|<span>锦程/);
});

test('对话工作台的标签页标题也带产品名', () => {
  const workspace = readSrc('views/ConversationWorkspace.vue');
  assert.match(workspace, /document\.title = 'Ginloop · 对话工作台'/);
  assert.doesNotMatch(workspace, /i3 对话工作台|锦程 · 对话工作台/);
  // 页头 logo 与交付台同一口径，不退回内部代号。
  assert.match(workspace, /<span class="logo" aria-hidden="true">G<\/span>/);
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
  for (const term of ['Ginloop', '智能应用工厂', '交付单元', 'Blueprint', 'Backlog', 'Verify']) {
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
// 文档白名单：旧名「i3 构建工作台」只允许出现在下列文件里（Gitee #IL3572）。
// 除白名单外，仓库内任何 .md / .html 一旦带上旧名，这条用例就失败——
// 防止新写的文档不自觉沿用已废止的产品名。
const DOC_OLD_NAME_ALLOWED = new Map([
  // —— 历史记录：正文按当时原样保留，只允许在文首出现「产品已更名」的注 ——
  // 对外定位文档：标题与首段已改用新名，正文的历史叙述按原样保留并加注。
  ['docs/whitepaper.md', '历史记录：对外定位白皮书，标题已用新名，正文历史叙述保留'],
  // 历史原型存档：正文一个字不改，只在 <!DOCTYPE html> 之后加一条注释。
  ['docs/prototypes/i3-composer_v2.1-wired.html', '历史记录：v2.1 原型存档，正文不改，仅文首注释'],
  ['docs/prototypes/i3-composer_v2.3.html', '历史记录：v2.3 原型存档，正文不改，仅文首注释'],
  ['docs/prototypes/i3-composer_v2.6.html', '历史记录：v2.6 原型存档，正文不改，仅文首注释'],
  // 历史自测记录：数字、截图引用与实测结论是当时的证据，改原文会让记录失真。
  ['docs/selftest-v27/自测报告.md', '历史记录：v2.7 自测报告，正文不改，仅文首加注'],
  ['docs/selftest-v32/自测报告.md', '历史记录：v3.2 自测报告，正文不改，仅文首加注'],
  // 历史规格与章程：写于更名之前，保留当时的措辞，仅文首加注。
  ['docs/superpowers/specs/2026-11-26-manuals-design.md', '历史记录：2026-11-26 规格稿，正文不改，仅文首加注'],
  ['.specify/memory/constitution.md', '历史记录：项目宪法，正文不改，仅文首加注'],
  // —— 不加注的两个文件：它们本身就在解释旧名，重复加注反而啰嗦 ——
  ['docs/glossary.md', '术语表禁区说明：只有在「用词禁区」一栏解释旧名已废止时才出现'],
  ['docs/adr/0001-product-name-jincheng.md', 'ADR 决策记录：命名决策必然要写明被替换的旧名'],
]);

// 不扫的目录：node_modules 是依赖，web/dist 是构建产物，.git 是版本库自身；
// 三者都不是仓库里被人读的文档，也不该为它们维护白名单。
const DOC_SCAN_SKIP_DIRS = new Set(['node_modules', '.git']);
const DOC_SCAN_SKIP_PATHS = new Set(['web/dist']);

const walkDocs = (root) => {
  const found = [];
  const walk = (dir) => {
    for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
      if (entry.isDirectory()) {
        if (DOC_SCAN_SKIP_DIRS.has(entry.name)) continue;
        const relDir = path.relative(root, path.join(dir, entry.name)).split(path.sep).join('/');
        if (DOC_SCAN_SKIP_PATHS.has(relDir)) continue;
        walk(path.join(dir, entry.name));
      } else if (/\.(md|html)$/i.test(entry.name)) {
        found.push(path.relative(root, path.join(dir, entry.name)).split(path.sep).join('/'));
      }
    }
  };
  walk(root);
  return found;
};

test('除白名单外，仓库内没有其它 .md / .html 含旧产品名', () => {
  const root = path.resolve(__dirname, '../..');
  const offenders = walkDocs(root).filter((rel) => {
    if (DOC_OLD_NAME_ALLOWED.has(rel)) return false;
    return fs.readFileSync(path.join(root, rel), 'utf8').includes(OLD_NAME);
  });
  assert.deepEqual(offenders, [],
    '以下文件含旧产品名「' + OLD_NAME + '」但不在白名单里，请改成「锦程」或补白名单与理由：\n  ' +
    offenders.join('\n  '));
});

test('白名单里的文件确实还带着旧名，且注在文件开头', () => {
  // 白名单不是免死金牌：文件若已被改写干净，条目就该删掉，避免清单失真。
  const root = path.resolve(__dirname, '../..');
  for (const rel of DOC_OLD_NAME_ALLOWED.keys()) {
    const full = path.join(root, rel);
    assert.ok(fs.existsSync(full), '白名单文件不存在：' + rel);
    const text = fs.readFileSync(full, 'utf8');
    assert.ok(text.includes(OLD_NAME), '白名单文件已无旧名，应从白名单移除：' + rel);
    // 加注文件（glossary 与 ADR 除外）第一处旧名必须在文首 8 行内，读者打开就知道以哪个名为准。
    if (rel === 'docs/glossary.md' || rel === 'docs/adr/0001-product-name-jincheng.md') continue;
    const head = text.split('\n').slice(0, 8).join('\n');
    assert.ok(head.includes('产品已更名为「锦程'), '文首缺更名注：' + rel);
  }
});
