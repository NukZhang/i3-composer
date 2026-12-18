// 前端不重判校验规则的自守卫（Gitee #IL48ZS T5）。
// 运行：node --test web/test/adStructureCodes.test.mjs
//
// 口径只有一句：稳定 issue code 只许活在后端（internal/domain），web/src 一处字面量都不许出现。
//
// 为什么这条值得单测：页面一旦按 code 分支写文案，就等于把「什么算阻断」「哪几道闸拦」
// 抄进了前端，后端改规则时页面会各说各话——这正是 T5 要收敛掉的「同一份结构在一个入口
// 被拒、在另一个入口被采信」。服务端给的是结论（authority / issues / designIssues /
// diff），页面只负责把结论换成一句话。
//
// 覆盖范围：17 个结构 code + 阶段闸 11 个 + 本阶段新增的闸/确认保护 code，一律从
// internal/domain 的常量表里扫出来，不在这里手抄清单——手抄的清单会随规则增加而漏。
import test from 'node:test';
import assert from 'node:assert/strict';
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

const __dirname = path.dirname(fileURLToPath(import.meta.url));
const repo = path.resolve(__dirname, '../..');
const domainDir = path.join(repo, 'internal/domain');
const srcDir = path.resolve(__dirname, '../src');

// issueCodeConstants 扫 internal/domain 非测试文件里的 `CodeXxx = "UPPER_CODE"` 常量。
function issueCodeConstants() {
  const out = new Map();
  for (const name of fs.readdirSync(domainDir)) {
    if (!name.endsWith('.go') || name.endsWith('_test.go')) continue;
    const text = fs.readFileSync(path.join(domainDir, name), 'utf8');
    const re = /^(?:\s*)(Code[A-Za-z0-9]+)\s*=\s*"([A-Z0-9_]+)"\s*$/gm;
    let m;
    while ((m = re.exec(text)) !== null) out.set(m[1], m[2]);
  }
  return out;
}

// walkSrc 收集 web/src 下全部 .vue / .js 文件。
function walkSrc(dir = srcDir, files = []) {
  for (const entry of fs.readdirSync(dir, { withFileTypes: true })) {
    const full = path.join(dir, entry.name);
    if (entry.isDirectory()) walkSrc(full, files);
    else if (/\.(vue|js)$/.test(entry.name)) files.push(full);
  }
  return files;
}

test('17 个结构 code 与阶段/闸 code 都能从 domain 扫出来', () => {
  const codes = issueCodeConstants();
  assert.ok(codes.size >= 35, `扫到的 code 太少（${codes.size}），守卫本身可能写错了`);
  // 抽查几条：结构层、阶段闸、本阶段新增，各一。
  const values = [...codes.values()];
  for (const name of ['CodeSequenceRefUnknown', 'CodeOpenQuestionBlocks']) {
    assert.ok(codes.has(name), `domain 里应有常量 ${name}`);
  }
  for (const value of ['SEQUENCE_REF_UNKNOWN', 'OPEN_QUESTION_BLOCKS_AUTHORIZATION',
    'AT_REQUIREMENT_UNCOVERED', 'CONFIRMED_OBJECT_CHANGED']) {
    assert.ok(values.includes(value), `domain 里应有 ${value}`);
  }
});

test('web/src 不出现任何 issue code 字面量：规则只许活在后端', () => {
  const codes = issueCodeConstants();
  const files = walkSrc();
  const hits = [];
  for (const file of files) {
    const text = fs.readFileSync(file, 'utf8');
    for (const [name, value] of codes) {
      // 只找带引号的字面量：注释里提一句规则名不算重判。
      if (text.includes(`'${value}'`) || text.includes(`"${value}"`) || text.includes('`' + value + '`')) {
        hits.push(`${path.relative(repo, file)} → ${value}（${name}）`);
      }
    }
  }
  assert.deepEqual(hits, [], '前端出现了后端 issue code 字面量：\n' + hits.join('\n'));
});
