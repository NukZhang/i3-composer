// 本机合成模型夹具（conve2e 端到端 dogfood 用）。
// 只按系统提示词与对话历史返回预置的 tool_calls，用来验证判断链与工具接线，
// 不代表任何模型能力。每轮脚本由「本轮最后一条 user 消息」选定：
//   - 人工消息：按关键词选脚本；
//   - 决策结论续跑：正文以「你批准了/你驳回了」开头（IL41ZH 的系统消息），按「（动作 …）」分支。
// 同一条 user 消息之后已经发出过几次工具调用，就是脚本的第几步。
import http from 'node:http';
import fs from 'node:fs';

const PORT = Number(process.env.PORT || 18121);
const LOG = process.env.STUB_LOG || '/tmp/conve2e/mock/stub.log';

const BRD = `# 对话工作台端到端验证 · 需求说明书

## 1. 背景
验证一条需求从空对话建项目到发布，全程只用对话工作台。

## 2. 目标
- 费用报销单元：提交领料单时校验逾期并冻结，打印凭条留痕。
- 运营看板单元：作为同期交付的第二个单元存在。

## 3. 范围
只覆盖费用报销单元的领料校验与凭条打印。
`;

const PRD = `# 费用报销 · PRD

## US-001 提交领料单时校验逾期
作为仓管员，我希望领料单超期时提交被拒绝并冻结，以便控制损耗。
- Task: 校验领料单逾期
- Acceptance: AC-001

## US-002 打印领料凭条
作为仓管员，我希望领料成功后打印凭条，以便交接留痕。
- Task: 打印凭条
- Acceptance: AC-002
`;

const AD = `# 费用报销 · 架构设计

## 模块
- requisition：领料单提交与校验
- receipt：凭条打印

## 数据
- conv.requisition.bill：领料单表，字段 bill_no、due_at、status
- conv.receipt.log：凭条打印记录
`;

const AT = `# 费用报销 · 验收用例

## AC-001 超期领料被冻结
Story: US-001
Given 领料单已超期
When 仓管员提交领料单
Then 提交被拒绝且领料单状态为已冻结

## AC-002 凭条打印留痕
Story: US-002
Given 领料单校验通过
When 仓管员打印凭条
Then 留痕记录写入且返回凭条编号
`;

const PROTO = `# 费用报销 · 原型说明

领料单列表页：展示单号、到期时间、状态；超期行标红并禁用「提交」。
凭条打印页：提交成功后展示凭条编号与打印按钮。
`;

const REVIEW = `# 代码评审报告

## 1. 评审结论
pass：当前提交的实现与 AT 场景一致，测试证据齐全，未发现阻塞缺陷。

<!-- i3-review-json {"verdict":"pass","summary":"实现与验收场景一致，无阻塞项"} -->
`;

function log(line) {
  try {
    fs.appendFileSync(LOG, new Date().toISOString() + ' ' + line + '\n');
  } catch { /* 日志失败不影响夹具作答 */ }
}

function joined(messages) {
  return messages.map((m) => (typeof m.content === 'string' ? m.content : '')).join('\n');
}

function lastOf(text, re) {
  const all = [...text.matchAll(re)];
  return all.length ? all[all.length - 1][1] : '';
}

function projectId(text) {
  // 项目 ID 只从「（pXXXX）」「项目 pXXXX」这类位置取：应答正文里的 p99ca。
  // 不能裸匹配 p+小写字母，否则评审结论里的 "pass" 会被当成项目 ID。
  return lastOf(text, /[（(]\s*(p[0-9a-z]{3,8})\s*[）)]/g) || lastOf(text, /项目\s+(p[0-9a-z]{3,8})(?![A-Za-z0-9])/g);
}

function generationId(text) {
  return lastOf(text, /(backlog_[A-Za-z0-9_]+)/g);
}

function itemIds(text) {
  return [...new Set([...text.matchAll(/"itemId":"(US-[0-9A-Za-z-]+)"/g)].map((m) => m[1]))];
}

function brdVersion(text) {
  // BRD 版本是 v0.x；取出现过的最大一版（0.2 优于 0.1）。
  const vs = [...text.matchAll(/v0\.(\d+)/g)].map((m) => Number(m[1]));
  if (!vs.length) return 'v0.1';
  return 'v0.' + Math.max(...vs);
}

const ACCEPTANCE_1 = ['当领料单已超期则提交被拒绝且状态为已冻结'];
const ACCEPTANCE_2 = ['当领料单校验通过则打印凭条返回凭条编号'];
const DATA = ['conv.requisition.bill', 'conv.receipt.log'];

function tool(name, args) {
  return { name, arguments: JSON.stringify(args) };
}

// 脚本返回 { calls: [...], final: (ctx) => string }。ctx 携带从历史里解析出的标识。
function scriptFor(input, text) {
  const proj = projectId(text);
  const gen = generationId(text);
  const ids = itemIds(text);

  if (input.includes('你批准了') || input.includes('你驳回了')) {
    const action = lastOf(input, /（动作\s*([a-z_]+)）/g);
    if (input.includes('你驳回了')) {
      return { calls: [], final: () => '收到驳回，我先停下，等你说明要改哪一处。' };
    }
    switch (action) {
      case 'confirm_brd':
        return {
          calls: [
            tool('create_unit', { proj, name: '费用报销', id: 'conv-fee' }),
            tool('create_unit', { proj, name: '运营看板', id: 'conv-ops' }),
          ],
          final: () => `BRD 已确认为当前口径。已在项目 ${proj} 下建两个交付单元：conv-fee（费用报销）、conv-ops（运营看板）。`,
        };
      case 'accept_artifact': {
        if (input.includes('的 PRD ')) {
          return {
            calls: [tool('accept_artifact', { unitId: 'conv-fee', artifact: 'AD', version: '1.0.1', reason: 'AD 与 PRD 口径一致' })],
            final: () => 'PRD 已接受为当前版本。按依赖顺序，接着提请接受 AD。',
          };
        }
        if (input.includes('的 AD ')) {
          return {
            calls: [tool('accept_artifact', { unitId: 'conv-fee', artifact: 'AT', version: '1.0.1', reason: 'AT 覆盖 PRD 的两条 Story' })],
            final: () => 'AD 已接受为当前版本。接着提请接受 AT。',
          };
        }
        return {
          calls: [],
          final: () => 'PRD、AD、AT 都已接受为当前版本，原型说明也已保存，可以锁定 Backlog 输入了。',
        };
      }
      case 'lock_backlog_inputs':
        return {
          calls: [tool('generate_backlog', { unitId: 'conv-fee' })],
          final: () => `输入快照已锁定。已按该快照发起 Backlog 生成：${gen || '（生成记录号见工具结果）'}。`,
        };
      case 'start_item_run':
        return {
          calls: [tool('get_unit_state', { unitId: 'conv-fee' })],
          final: () => '已批准并启动 US-01 的交付流水线。当前状态见上方工具证据；跑完后我再记录验收结论。',
        };
      case 'decide_check': {
        if (input.includes('AC-001')) {
          return {
            calls: [tool('propose_decide_check', { unitId: 'conv-fee', itemId: 'AC-002', verdict: 'pass', note: '按 AT 场景 AC-002 手验通过' })],
            final: () => 'AC-001 已记录为通过。接着提请记录 AC-002。',
          };
        }
        if (input.includes('AC-002')) {
          return {
            calls: [tool('propose_tag_unit', { unitId: 'conv-fee', version: 'v1.0.0', note: '测试全过、验收清单全部通过，提请打 tag 进发布池' })],
            final: () => '两条验收结论都已记录。提请给 conv-fee 打 tag。',
          };
        }
        return { calls: [], final: () => '验收结论已记录。' };
      }
      case 'tag_unit':
        return {
          calls: [tool('propose_release', { proj, units: ['conv-fee'], mode: 'full', note: '首批发布' })],
          final: () => 'conv-fee 已打 tag 并进入发布池。发布卡已发出，请在卡片上选择目标环境。',
        };
      case 'create_release':
        return {
          calls: [tool('get_unit_state', { unitId: 'conv-fee' })],
          final: () => '发布批次已按你选的环境创建，状态见工具证据。',
        };
      default:
        return { calls: [], final: () => '收到决策结论，继续推进。' };
    }
  }

  if (/建个项|建个项目|立项/.test(input)) {
    return {
      calls: [tool('create_project', { name: '对话工作台端到端验证', start: 'brd' })],
      final: () => `项目已建好（${proj}），当前会话已绑定到它，并生成了 0.1 的空白 BRD。接下来写 BRD。`,
    };
  }
  if (/BRD/.test(input) && /正式需求|写/.test(input)) {
    return {
      calls: [
        tool('save_artifact_draft', { unitId: proj, kind: 'BRD', content: BRD, summary: '补齐项目目标与范围' }),
        tool('confirm_brd', { proj, version: brdVersion(text), reason: '初始需求口径，作为本轮交付依据' }),
      ],
      final: (c) => `BRD 已保存为 ${c.brd}，确认卡已发出，等你批准。`,
    };
  }
  if (/PRD/.test(input) && /写|起草/.test(input)) {
    return {
      calls: [
        tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'PRD', content: PRD, summary: '两条 Story' }),
        tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'AD', content: AD, summary: '模块与数据设计' }),
        tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'AT', content: AT, summary: '两条 Given/When/Then 用例' }),
        tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'Proto', content: PROTO, summary: '原型说明' }),
      ],
      final: () => 'conv-fee 的 PRD、AD、AT 与原型说明草稿都已保存（各 1.0.1）。要接受哪一版时我会逐版提卡。',
    };
  }
  if (/接受这版 AT|补接受 AT|接受 AT/.test(input)) {
    return {
      calls: [
        tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'AT', content: AT + '\n## AC-003 查询领料单状态\nStory: US-001\nGiven 领料单已存在\nWhen 仓管员查询领料单\nThen 返回当前状态\n', summary: '补一条查询用例' }),
        tool('accept_artifact', { unitId: 'conv-fee', artifact: 'AT', version: '1.0.3', reason: '补齐第三条用例后接受为当前版本' }),
      ],
      final: () => '已保存 AT 1.0.3 并提请接受为当前版本，卡已发出。',
    };
  }
  if (/接受/.test(input)) {
    return {
      calls: [
        tool('accept_artifact', { unitId: 'conv-fee', artifact: 'AT', version: '1.0.1', reason: '先试着接受 AT' }),
        tool('accept_artifact', { unitId: 'conv-fee', artifact: 'PRD', version: '1.0.1', reason: 'PRD 是本轮需求口径' }),
      ],
      final: () => '按依赖顺序应先接受 PRD：直接接受 AT 被前置条件拦住（原因见工具证据）。已改为先提请接受 PRD。',
    };
  }
  if (/发起发布|发布出去|发一版/.test(input)) {
    return {
      calls: [tool('propose_release', { proj, units: ['conv-fee'], mode: 'full', note: '首批发布' })],
      final: () => '发布卡已发出，请在卡片上选择目标环境（SIT / UAT / 预发 / 生产）。',
    };
  }
  if (/锁定/.test(input)) {
    return {
      calls: [tool('lock_backlog_inputs', { unitId: 'conv-fee' })],
      final: () => '锁定输入是人的确认，卡已发出，等你批准。',
    };
  }
  if (/确认.*Backlog/i.test(input)) {
    const first = ids[0] || 'US-01';
    const second = ids[1] || 'US-02';
    return {
      calls: [
        tool('confirm_backlog_generation', { unitId: 'conv-fee', generationId: gen, confirm: 'pass', note: '按锁定输入确认' }),
        tool('create_backlog_item', { unitId: 'conv-fee', title: '提交领料单时校验逾期并冻结', description: '来自 Backlog US-001' }),
        tool('create_backlog_item', { unitId: 'conv-fee', title: '打印领料凭条并留痕', description: '来自 Backlog US-002' }),
        tool('update_item_inputs', { unitId: 'conv-fee', itemId: first, acceptance: ACCEPTANCE_1, data: DATA, acceptBy: 'BA 业务', complyBy: 'SA 系统' }),
        tool('update_item_inputs', { unitId: 'conv-fee', itemId: second, acceptance: ACCEPTANCE_2, data: DATA, acceptBy: 'BA 业务', complyBy: 'SA 系统' }),
      ],
      final: () => 'Backlog 已确认。工作项已建并补齐准入输入（验收口径、数据范围、责任人）。可以启动执行了。',
    };
  }
  if (/启动/.test(input)) {
    const m = input.match(/US-0\d/);
    const item = m ? m[0] : 'US-01';
    return {
      calls: [
        tool('get_item_detail', { unitId: 'conv-fee', itemId: item }),
        tool('propose_start_item_run', { unitId: 'conv-fee', itemId: item, reason: 'Backlog 已确认、准入输入齐全' }),
      ],
      final: (c) => `已读回 ${item} 的准入与阶段，启动了交付提请卡，等你批准。`,
    };
  }
  if (/打 tag/.test(input)) {
    return {
      calls: [tool('propose_tag_unit', { unitId: 'conv-fee', version: 'v1.0.0', note: '测试全过、验收清单全部通过，提请打 tag 进发布池' })],
      final: () => '已读回工作项：五步完成、两条验收通过。提请给 conv-fee 打 tag。',
    };
  }
  if (/记录验收|跑完/.test(input)) {
    return {
      calls: [
        tool('get_item_detail', { unitId: 'conv-fee', itemId: 'US-01' }),
        tool('review_item', { unitId: 'conv-fee', itemId: 'US-01' }),
        tool('propose_decide_check', { unitId: 'conv-fee', itemId: 'AC-001', verdict: 'pass', note: '按 AT 场景 AC-001 手验通过' }),
      ],
      final: () => '执行已完成，代码评审为 pass（见工具证据）。提请记录 AC-001 的验收结论。',
    };
  }
  return { calls: [], final: () => '我需要更具体的信息才能继续：可以说要建项目、写 BRD、写制品、锁定输入或启动执行。' };
}

function reply(res, content, finish = 'stop', calls = []) {
  const body = {
    id: 'chatcmpl-fixture-' + Date.now(),
    object: 'chat.completion',
    model: 'fixture-model',
    choices: [{
      index: 0,
      message: { role: 'assistant', content, ...(calls.length ? { tool_calls: calls } : {}) },
      finish_reason: calls.length ? 'tool_calls' : finish,
    }],
    usage: { prompt_tokens: 1, completion_tokens: 1, total_tokens: 2 },
  };
  res.writeHead(200, { 'Content-Type': 'application/json' });
  res.end(JSON.stringify(body));
}

function plainText(system, prompt) {
  if (/规划师/.test(system)) return '# plan.md\n\n## 实施步骤\n1. 实现领料校验；2. 实现凭条打印；3. 补测试。\n\n## tasks.md\n- T1 校验\n- T2 打印\n';
  if (/评审专家|Code Reviewer/.test(system)) return REVIEW;
  if (/规格分析师/.test(system)) return '# spec.md\n\n## 业务目标\n按 AT 场景实现领料校验与凭条打印。\n\n## 验收场景\n覆盖 AC-001、AC-002。\n';
  if (/澄清/.test(system)) return '口径已明确，无待澄清问题。';
  return '已按当前上下文完成。';
}

const server = http.createServer((req, res) => {
  if (req.method !== 'POST' || !req.url.endsWith('/chat/completions')) {
    res.writeHead(404).end();
    return;
  }
  let raw = '';
  req.on('data', (d) => { raw += d; });
  req.on('end', () => {
    let body = {};
    try { body = JSON.parse(raw); } catch { /* 非法 JSON 按空请求处理 */ }
    const messages = Array.isArray(body.messages) ? body.messages : [];
    const tools = Array.isArray(body.tools) ? body.tools : [];
    if (!tools.length) {
      const system = messages.find((m) => m.role === 'system')?.content || '';
      const prompt = messages.filter((m) => m.role === 'user').map((m) => m.content).join('\n');
      log('plain ' + (body.model || '') + ' sys=' + system.slice(0, 24));
      reply(res, plainText(system, prompt));
      return;
    }
    let lastUser = -1;
    for (let i = 0; i < messages.length; i++) if (messages[i].role === 'user') lastUser = i;
    const system = messages.find((m) => m.role === 'system')?.content || '';
    // 评审/规格/方案走的是另一套系统提示词（带只读工具或纯文本），不是对话工作台的
    // Super Agent：先按系统提示词分流，否则评审轮会被当成又一句用户需求去开卡。
    if (/评审专家|Code Reviewer|规格分析师|规划师/.test(system)) {
      log('plain-with-tools ' + system.slice(0, 24));
      reply(res, plainText(system, ''));
      return;
    }
    const input = lastUser >= 0 ? String(messages[lastUser].content || '') : '';
    const steps = messages.slice(lastUser + 1).filter((m) => m.role === 'assistant' && m.tool_calls?.length).length;
    const text = joined(messages);
    const script = scriptFor(input, text);
    const ctx = { proj: projectId(text), brd: brdVersion(text), gen: generationId(text), ids: itemIds(text) };
    if (steps < script.calls.length) {
      const call = script.calls[steps];
      log(`tool step=${steps + 1}/${script.calls.length} name=${call.name} input=${JSON.stringify(input.slice(0, 60))}`);
      reply(res, '', 'tool_calls', [{
        id: 'call_' + (steps + 1),
        type: 'function',
        function: { name: call.name, arguments: call.arguments },
      }]);
      return;
    }
    const final = script.final(ctx);
    log(`final steps=${steps} input=${JSON.stringify(input.slice(0, 60))}`);
    reply(res, final);
  });
});

server.listen(PORT, '127.0.0.1', () => {
  log('fixture listening on ' + PORT);
  console.log('fixture listening on ' + PORT);
});
