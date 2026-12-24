import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const readSrc = (rel) => fs.readFileSync(path.resolve(__dirname, '../src', rel), 'utf8');

test('全局样式覆写 input[type="checkbox"] 与 input[type="radio"]，防止被全局 input width:100% 撑开（#IL5SL6）', () => {
  const appCss = readSrc('styles/app.css');

  const inputRuleIdx = appCss.indexOf('input,textarea,select{');
  assert.ok(inputRuleIdx >= 0, 'app.css 应包含全局 input,textarea,select 规则');

  const checkboxRuleMatch = appCss.match(/input\[type="checkbox"\],input\[type="radio"\]\{([^}]+)\}/);
  assert.ok(checkboxRuleMatch, 'app.css 应声明 input[type="checkbox"],input[type="radio"] 全局覆写');
  assert.ok(
    checkboxRuleMatch.index > inputRuleIdx,
    '复选框/单选框覆写必须位于全局 input 规则之后，确保层叠生效',
  );

  const body = checkboxRuleMatch[1];
  assert.match(body, /\bwidth:\s*auto\b/, '必须覆写 width:auto 防止撑满整行');
  assert.match(body, /\bheight:\s*auto\b/, '必须覆写 height:auto');
  assert.match(body, /\bpadding:\s*0\b/, '必须清除文本框内边距');
  assert.match(body, /\bmargin:\s*0\b/, '必须清除默认外边距');
  assert.match(body, /\bflex:\s*0 0 auto\b/, '在 flex 容器中禁止伸缩');
  assert.match(body, /\bcursor:\s*pointer\b/, '复选框/单选框应具备可点击指针');
  assert.match(body, /\baccent-color:\s*var\(--accent\)/, '应使用主题强调色');

  assert.match(appCss, /\.check-row\{[^}]*display:\s*flex[^}]*align-items:\s*flex-start[^}]*gap:\s*8px[^}]*cursor:\s*pointer/);
});

test('AddProjectModal 三个复选框均使用 check-row 左对齐容器且不再引用未定义变量 --fz-sm（#IL5SL6）', () => {
  const modalVue = readSrc('components/AddProjectModal.vue');

  assert.doesNotMatch(modalVue, /--fz-sm/, '不应引用样式表中未定义的 --fz-sm');
  assert.match(
    modalVue,
    /<label class="row check-row"[^>]*>\s*<input id="project-private"[^>]*type="checkbox"[^>]*\/>\s*<span>设为私有项目/s,
  );
  assert.match(
    modalVue,
    /<label v-else class="row check-row"[^>]*>\s*<input id="repo-auto-pr"[^>]*type="checkbox"[^>]*\/>\s*<span>交付后自动提交评审/s,
  );
  assert.match(
    modalVue,
    /<label class="row check-row"[^>]*>\s*<input id="workspace-private"[^>]*type="checkbox"[^>]*\/>\s*<span>私有工作空间/s,
  );
});
