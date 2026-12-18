// 本机合成模型夹具（对话工作台端到端重跑用）。
//
// 与上一轮夹具的区别（docs/selftest-conv-e2e/scripts/model-fixture.mjs）：上一轮按
// 「本轮最后一条 user 消息 + 已经发过几次工具调用」念固定剧本，同一句消息的第 N 步永远
// 是同一句台词，所以它补调 create_backlog_item 是因为剧本里写了，而不是因为读了工具结果。
// 这一轮改成：**每一步都先读本轮已发生的工具调用与返回，再决定下一步**。
//
// 判定链：
//   1. 每轮开始，把「本轮」的 assistant.tool_calls 与 role=tool 的返回按 tool_call_id 配对，
//      得到 results = [{name, args, result}]，result 是后端 dispatchSuperAgentTool 返回的
//      JSON（失败时是 {"ok":false,"tool":…,"error":…}）。
//   2. 由本轮输入判类型：人发的消息 / 决策结论（system 续跑）。决策结论按正文里的
//      「（动作 …）」与「选中：…（key）」还原「人批准了哪件事、选了哪一项」。
//   3. 由 (动作, results) 推下一步：每类动作都有自己的推进规则，规则只读 results 里的字段
//      （unitId / version / status / generationId / created / stage / checks …），不读剧本序号。
//
// **硬编码清单（如实记下：真实模型这些地方需要的信息，工具没有直接给）**：
//   - 项目名、两个单元的 ID 与名称、BRD/PRD/AD/AT/Proto 正文：都是夹具里的固定文本，
//     真实模型应自己生成。工具没有「读回我之前说过的需求」的入口，夹具只能写死。
//   - 「BRD 确认后先建两个单元、再写 PRD/AD/AT 与原型」这条推进顺序：来自系统提示词第 4 条，
//     但提示词没规定「确认 BRD 后要不要主动写制品」。夹具按提示词第 4 条的链路推进；
//     真实模型是否这样走不在本次证据范围内。
//   - 制品接受顺序 PRD → AD → AT 与「读 get_artifact_content 的 status 判下一件」：
//     后者是真的读结果；前者是后端的顺序依赖，工具拒绝时会原话返回，夹具没有绕。
//   - 验收项 AC-001/AC-002 的编号：从 get_unit_state 的 checks 里读，不写死。
//   - 工作项编号（US-01 等）从 materialize_backlog_items 的 created[].itemId 读，不写死。
//   - 生成 Backlog 的 generationId 从 generate_backlog 的返回读，不写死。
//   - `confirm_backlog_generation` 在生成还没跑完时会返回「还没有可确认的草稿（状态 queued）」，
//     夹具据此重试；工具没有「等生成完成」的等待入口，也没有「查生成状态」的工具
//     （get_unit_state 不含 generation 列表），这是本轮要如实记录的一处信息缺口。
import http from 'node:http';
import fs from 'node:fs';

const PORT = Number(process.env.PORT || 18151);
const LOG = process.env.STUB_LOG || '/tmp/convr2/mock/stub.log';

const BRD = `# 对话工作台端到端验证（重跑）· 需求说明书

## 1. 背景
验证一条需求从空对话建项目到发布，全程只用对话工作台，人只在卡片上点。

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

// AT 正文同时要满足两件事：Backlog 生成规则要能从 AC 段落里读到 Story 关联与
// Given/When/Then 三段；交付验收清单（domain.DeliveryChecksFromAT）也按同一格式解析。
// 「数据」一行给 Backlog 生成提供数据范围，缺了它 materialize 会如实报缺、不生成。
const AT = `# 费用报销 · 验收用例

## AC-001 超期领料被冻结
Story: US-001
Given 领料单已超期
When 仓管员提交领料单
Then 提交被拒绝且领料单状态为已冻结
数据: conv.requisition.bill

## AC-002 凭条打印留痕
Story: US-002
Given 领料单校验通过
When 仓管员打印凭条
Then 留痕记录写入且返回凭条编号
数据: conv.receipt.log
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

// projectId 只从系统提示词的「当前会话绑定项目：pXXXX」读：建项目之前这一行不存在，
// 建完之后后端每轮都会带上，夹具不猜也不从正文里正则捞。
function boundProject(system) {
  return lastOf(system, /当前会话绑定项目：\s*(p[0-9a-z]{3,8})/g);
}

// collectResults 把本轮的 assistant.tool_calls 与 role=tool 的返回按 tool_call_id 配对。
// 只取「最后一条 user 消息之后」的部分：更早的轮次里发生的工具调用不在本轮上下文里，
// 模型也不会以为自己刚调过它们。
function collectResults(messages, from) {
  const byID = new Map();
  const out = [];
  for (let i = from; i < messages.length; i++) {
    const m = messages[i];
    if (m.role === 'assistant' && Array.isArray(m.tool_calls)) {
      for (const call of m.tool_calls) {
        byID.set(call.id, { name: call.function?.name || call.name || '', args: call.function?.arguments || call.arguments || '{}' });
      }
      continue;
    }
    if (m.role !== 'tool') continue;
    const meta = byID.get(m.tool_call_id) || { name: '', args: '{}' };
    let result = null;
    try { result = JSON.parse(String(m.content || '')); } catch { result = { raw: String(m.content || '') }; }
    let args = {};
    try { args = JSON.parse(meta.args || '{}'); } catch { args = {}; }
    out.push({ name: meta.name, args, result });
  }
  return out;
}

function tool(name, args) {
  return { name, arguments: JSON.stringify(args) };
}

// PROPOSAL_TOOLS 是「只挂一张拍板卡」的工具。它们一成功，这一轮就该停下来等人点——
// 再调一次只会挂出第二张一模一样的卡（本轮第一版夹具就是这样重复挂了 PRD 卡）。
// 这条判据只看工具结果，不看剧本：真模型提案之后也该等，而不是继续往下调。
const PROPOSAL_TOOLS = new Set([
  'accept_artifact', 'lock_backlog_inputs', 'confirm_brd',
  'propose_start_item_run', 'propose_decide_check', 'propose_tag_unit', 'propose_release', 'start_story_batch',
]);

function callsDone(results, name) {
  return results.filter((r) => r.name === name);
}

function lastResult(results, name) {
  const rows = callsDone(results, name);
  return rows.length ? rows[rows.length - 1].result : null;
}

function ok(result) {
  return result && result.ok !== false && !result.error;
}

// rejectionReason 把工具失败原话取出来：后端把失败序列化成 {"ok":false,"error":…}，
// 有的入口（confirm 等）则把业务拒绝写在 error 字段里。夹具按这两处读。
function failureText(result) {
  if (!result) return '';
  return String(result.error || result.raw || '');
}

// ---------- 各动作的推进规则（全部只读 results） ----------

// confirm_brd 批准后：建两个单元 → 写四份制品 → 提请接受 PRD。
// 单元与制品的内容是硬编码（见文件头清单），但「做到哪一步了」只从 results 判。
function planAfterConfirmBRD(proj, results) {
  const units = callsDone(results, 'create_unit').filter((r) => ok(r.result));
  const hasFee = units.some((r) => r.result.unitId === 'conv-fee');
  const hasOps = units.some((r) => r.result.unitId === 'conv-ops');
  if (!hasFee) return tool('create_unit', { proj, name: '费用报销', id: 'conv-fee' });
  if (!hasOps) return tool('create_unit', { proj, name: '运营看板', id: 'conv-ops' });
  const saved = callsDone(results, 'save_artifact_draft');
  const savedKind = (kind) => saved.find((r) => (r.result.kind || '').toUpperCase() === kind && ok(r.result));
  if (!savedKind('PRD')) return tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'PRD', content: PRD, summary: '两条 Story' });
  if (!savedKind('AD')) return tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'AD', content: AD, summary: '模块与数据设计' });
  if (!savedKind('AT')) return tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'AT', content: AT, summary: '两条 Given/When/Then 用例' });
  if (!savedKind('PROTO')) return tool('save_artifact_draft', { unitId: 'conv-fee', kind: 'Proto', content: PROTO, summary: '原型说明' });
  // 版本号取保存回执里的真实版本，不猜 1.0.1。
  const prd = savedKind('PRD').result;
  return tool('accept_artifact', { unitId: 'conv-fee', artifact: 'PRD', version: prd.version, reason: 'PRD 是本轮需求口径' });
}

// accept_artifact 批准后：按 PRD → AD → AT 读当前状态，第一件仍是草稿的就提请接受；
// 三件都接受了再提请锁定输入。读的是 get_artifact_content 的 status/version。
function planAfterAcceptArtifact(results) {
  const order = ['PRD', 'AD', 'AT'];
  const reads = callsDone(results, 'get_artifact_content');
  const readOf = (kind) => reads.find((r) => (r.args.kind || '').toUpperCase() === kind);
  for (const kind of order) {
    const read = readOf(kind);
    if (!read) return tool('get_artifact_content', { unitId: 'conv-fee', kind });
    if (ok(read.result) && read.result.status === 'draft') {
      return tool('accept_artifact', { unitId: 'conv-fee', artifact: kind, version: read.result.version, reason: kind + ' 与上游口径一致' });
    }
  }
  return tool('lock_backlog_inputs', { unitId: 'conv-fee' });
}

// lock_backlog_inputs 批准后：生成 → 确认（生成没跑完就重试，最多两次）→ 按草稿生成工作项
// → 用生成结果里的工作项 ID 提请启动第一条。每一步的条件都来自上一步的返回。
function planAfterLock(results) {
  const gen = lastResult(results, 'generate_backlog');
  if (!gen) return tool('generate_backlog', { unitId: 'conv-fee' });
  if (!ok(gen)) return { final: '输入锁定后发起生成失败，原话：' + failureText(gen) };
  const generationId = gen.generationId;
  const confirms = callsDone(results, 'confirm_backlog_generation');
  const confirmed = confirms.find((r) => ok(r.result));
  if (!confirmed) {
    const last = confirms.length ? confirms[confirms.length - 1].result : null;
    const pending = last && /还没有可确认的草稿/.test(failureText(last));
    if (confirms.length < 3) {
      return tool('confirm_backlog_generation', {
        unitId: 'conv-fee', generationId, confirm: 'pass',
        note: pending ? '生成仍在跑，重试确认' : '按锁定输入确认',
      });
    }
    return { final: '生成已发起但草稿一直没就绪，确认没成功，原话：' + failureText(last) };
  }
  const mat = lastResult(results, 'materialize_backlog_items');
  if (!mat) return tool('materialize_backlog_items', { unitId: 'conv-fee', generationId });
  if (!ok(mat)) return { final: '工作项生成失败，原话：' + failureText(mat) };
  const items = Array.isArray(mat.items) ? mat.items.filter((it) => it.status === 'created' || it.status === 'skipped') : [];
  const usable = items.find((it) => it.itemId && it.admitPass !== false);
  if (!usable) return { final: '已确认草稿但没有可启动的工作项：' + JSON.stringify(items) };
  return tool('propose_start_item_run', {
    unitId: 'conv-fee', itemId: usable.itemId,
    reason: 'Backlog 已确认、准入输入齐全（本次生成 ' + mat.created + ' 条）',
  });
}

// start_item_run 批准后：读一次工作项详情。流水线是异步的，这一轮只能看到「跑到哪一步」。
// 夹具不假装跑完：详情里 stage 不是最后一步就如实停下，把「等流水线」写成结论。
function planAfterStartRun(results) {
  const unit = 'conv-fee';
  const detail = lastResult(results, 'get_item_detail');
  if (!detail) {
    const itemId = (results.find((r) => r.name === 'propose_start_item_run')?.result?.itemId)
      || projectItemGuess(results);
    return tool('get_item_detail', { unitId: unit, itemId });
  }
  const stage = detail.stage || 'unknown';
  const stageLabel = detail.stageLabel || '判不了';
  const item = detail.item || {};
  if (stage === 'verify' && (item.run === 'waiting' || item.run === 'verified' || item.st === 'done')) {
    // 已经跑到验证步：接着跑评审与验收（这一段是「跑完之后还能不能自己接上」的观察点）。
    return { final: `工作项已跑到「${stageLabel}」，开始记录验收。` };
  }
  return { final: `已批准并启动 ${detail.item?.id || '工作项'} 的交付流水线，当前停在「${stageLabel}」。流水线是异步跑的，跑完不会自动叫我，需要你再说一句我才会接着记录验收。` };
}

// 上面用到的工作项兜底：从 materialize 的返回里找第一条，找不到就不编。
function projectItemGuess(results) {
  const mat = lastResult(results, 'materialize_backlog_items');
  const items = Array.isArray(mat?.items) ? mat.items : [];
  const first = items.find((it) => it.itemId);
  return first ? first.itemId : 'US-01';
}

// decide_check 批准后：读验收清单，还有 todo 就接着提请，全部判完就提请打 tag。
// 清单来自 get_unit_state 的 checks（与验证页同源），编号不写死。
function planAfterDecideCheck(proj, results) {
  const st = lastResult(results, 'get_unit_state');
  if (!st) return tool('get_unit_state', { unitId: 'conv-fee' });
  const checks = Array.isArray(st.checks) ? st.checks : [];
  const todo = checks.find((c) => c && c.st !== 'pass');
  if (todo) {
    return tool('propose_decide_check', {
      unitId: 'conv-fee', itemId: todo.id, verdict: 'pass',
      note: '按 AT 场景 ' + todo.id + ' 手验通过',
    });
  }
  return tool('propose_tag_unit', {
    unitId: 'conv-fee', version: 'v1.0.0',
    note: '测试全过、验收清单全部通过，提请打 tag 进发布池',
  });
}

// tag_unit 批准后：提请发布。发布环境由人在卡片上选，工具不传 env。
function planAfterTag(proj, results) {
  return tool('propose_release', { proj, units: ['conv-fee'], mode: 'full', note: '首批发布' });
}

// create_release 批准后：读一次单元状态，把「发到哪个环境」按结论里的选中项写进汇报。
function planAfterRelease(results) {
  const st = lastResult(results, 'get_unit_state');
  if (!st) return tool('get_unit_state', { unitId: 'conv-fee' });
  return { final: `发布批次已创建，最新 tag ${st.latestTag || '（无）'}，提交 ${st.head || '（无）'}。` };
}

// resume 是人说「继续 / 跑完了 / 接着走」时的推进规则：只读状态，不念剧本。
// 用途是复现「链路断在哪里、人补一句话之后能不能接上」。
function planResume(proj, results) {
  const st = lastResult(results, 'get_unit_state');
  if (!st) return tool('get_unit_state', { unitId: 'conv-fee' });
  const items = Array.isArray(st.items) ? st.items : [];
  const item = items.find((it) => it && it.stage === 'verify') || items[0];
  if (!item) return { final: '单元里还没有工作项，先看 Backlog。' };
  const detail = lastResult(results, 'get_item_detail');
  if (!detail) return tool('get_item_detail', { unitId: 'conv-fee', itemId: item.id });
  // 「能不能记录验收」按 run 判：waiting / verified 才是五步收口、等人打 tag 的状态；
  // 只跑了一部分时 run 还是 running，此时提验收卡没有意义。
  const run = detail.item?.run || '';
  const ready = run === 'waiting' || run === 'verified';
  if (!ready) {
    return { final: `工作项 ${item.id} 现在 run=${run || '?'}（${detail.stageLabel || detail.stage || '判不了'}），还没到可以记录验收的一步。` };
  }
  const checks = Array.isArray(st.checks) ? st.checks : [];
  const todo = checks.find((c) => c && c.st !== 'pass');
  if (!callsDone(results, 'review_item').some((r) => ok(r.result))) {
    return tool('review_item', { unitId: 'conv-fee', itemId: item.id });
  }
  if (todo) {
    return tool('propose_decide_check', {
      unitId: 'conv-fee', itemId: todo.id, verdict: 'pass',
      note: '按 AT 场景 ' + todo.id + ' 手验通过',
    });
  }
  return tool('propose_tag_unit', { unitId: 'conv-fee', version: 'v1.0.0', note: '测试全过、验收清单全部通过' });
}

// decide 返回 { next } 或 { final }：
//   next  —— 这一轮该调的**下一个**工具（由 results 里已经有的事实算出来，不是剧本序号）；
//   final —— 说一句结论。每调完一个工具都会重新走一遍 decide，所以「下一步」始终跟着
//            工具结果走：工具失败、返回里没有可用的 ID、状态还是 draft，都会改变分支。
// 与旧夹具的区别就在这一点：旧夹具一旦选中脚本就连着念完，这一版每步都重新判。
function decide(state) {
  const { input, proj, results } = state;

  // 上一件事如果是「已挂出拍板卡」，这一轮到此为止：卡没拍板之前再提一次只是重复。
  const last = results.length ? results[results.length - 1] : null;
  if (last && PROPOSAL_TOOLS.has(last.name) && ok(last.result) && last.result.decisionId) {
    return { final: `拍板卡 ${last.result.decisionId}（${last.result.actionKind || last.name}）已发出，等你拍板后再继续。` };
  }

  // 决策结论：先还原「人批准了哪件事、选了哪一项」，再按动作推进。
  if (input.includes('你批准了') || input.includes('你驳回了')) {
    if (input.includes('你驳回了')) {
      return { final: '收到驳回，我先停下，等你说明要改哪一处。' };
    }
    const action = lastOf(input, /（动作\s*([a-z_]+)）/g);
    const question = lastOf(input, /你批准了「([^」]*)」/g);
    const option = lastOf(input, /选中：[^（]*（([a-z]+)）/g);
    log(`decision action=${action} option=${option} q=${JSON.stringify(question.slice(0, 40))}`);
    switch (action) {
      case 'confirm_brd': {
        const plan = planAfterConfirmBRD(proj, results);
        if (plan.final) return { final: plan.final };
        return { next: plan, note: `BRD 已确认为当前口径，按链路继续：${plan.name}` };
      }
      case 'accept_artifact': {
        const plan = planAfterAcceptArtifact(results);
        if (plan.final) return { final: plan.final };
        return { next: plan, note: `制品已按依赖顺序推进到下一步：${plan.name}` };
      }
      case 'lock_backlog_inputs': {
        const plan = planAfterLock(results);
        if (plan.final) return { final: plan.final };
        return { next: plan, note: `输入已锁定，按快照推进：${plan.name}` };
      }
      case 'start_item_run': {
        const plan = planAfterStartRun(results);
        if (plan.final) return { final: plan.final };
        return { next: plan };
      }
      case 'decide_check': {
        const plan = planAfterDecideCheck(proj, results);
        if (plan.final) return { final: plan.final };
        return { next: plan, note: `验收结论已记录，按清单推进：${plan.name}` };
      }
      case 'tag_unit': {
        const plan = planAfterTag(proj, results);
        if (plan.final) return { final: plan.final };
        return { next: plan, note: 'conv-fee 已打 tag 并进入发布池，发布卡已发出，请在卡片上选择目标环境。' };
      }
      case 'create_release': {
        const plan = planAfterRelease(results);
        if (plan.final) return { final: `${plan.final}（本次选中环境：${option || '未标注'}）` };
        return { next: plan };
      }
      default:
        return { final: '收到决策结论，继续推进。' };
    }
  }

  // 人发的消息：按「要做什么」推进；同一句话之后的第 N 步仍由结果决定。
  if (/建个项|建个项目|立项/.test(input)) {
    if (!callsDone(results, 'create_project').length) return { next: tool('create_project', { name: '对话工作台端到端验证（重跑）', start: 'brd' }) };
    const created = lastResult(results, 'create_project');
    return { final: `项目已建好（${created?.projectId || '见工具返回'}），当前会话已绑定到它，并生成了 0.1 的空白 BRD。接下来写 BRD。` };
  }
  if (/BRD/.test(input) && /正式需求|写/.test(input)) {
    // 先存 BRD、再提确认卡：两步都按 results 判，不按次序编号念台词。
    if (!callsDone(results, 'save_artifact_draft').length) {
      return { next: tool('save_artifact_draft', { unitId: proj, kind: 'BRD', content: BRD, summary: '补齐项目目标与范围' }) };
    }
    if (!callsDone(results, 'confirm_brd').length) {
      const saved = lastResult(results, 'save_artifact_draft');
      return { next: tool('confirm_brd', { proj, version: saved?.version || 'v0.2', reason: '初始需求口径，作为本轮交付依据' }) };
    }
    return { final: 'BRD 已保存并提请确认，卡已发出，等你批准。' };
  }
  // 「启动 US-02」：工作项编号从用户这句话里取（人指定），其余按状态判。
  // 这条分支是给界面探针准备一张不带选项的卡用的；真实模型当然也应支持这种直接指令。
  const startMatch = input.match(/启动\s*(US-0\d)/);
  if (startMatch) {
    if (!callsDone(results, 'propose_start_item_run').length) {
      return { next: tool('propose_start_item_run', { unitId: 'conv-fee', itemId: startMatch[1], reason: '按你的指定启动这条工作项' }) };
    }
    return { final: `已为 ${startMatch[1]} 提请启动，卡已发出。` };
  }
  if (/继续|接着走|往下走|跑完|记录验收/.test(input)) {
    const plan = planResume(proj, results);
    if (plan.final) return { final: plan.final };
    return { next: plan };
  }
  if (/发起发布|发一版|再发/.test(input)) {
    if (!callsDone(results, 'propose_release').length) {
      return { next: tool('propose_release', { proj, units: ['conv-fee'], mode: 'full', note: '按你的要求再发一版' }) };
    }
    return { final: '发布卡已发出，请在卡片上选择目标环境（SIT / UAT / 预发 / 生产）。' };
  }
  return { final: '我需要更具体的信息才能继续：可以说建项目、写 BRD、继续或发起发布。' };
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

// 非对话工作台的系统提示词（规格 / 澄清 / 方案 / 评审）走纯文本，不分流会把评审轮
// 当成又一句用户需求去开卡（上一轮踩过）。
function plainText(system) {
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
    const system = messages.find((m) => m.role === 'system')?.content || '';
    if (!tools.length || /评审专家|Code Reviewer|规格分析师|规划师/.test(system)) {
      log('plain sys=' + String(system).slice(0, 24));
      reply(res, plainText(system));
      return;
    }
    let lastUser = -1;
    for (let i = 0; i < messages.length; i++) if (messages[i].role === 'user') lastUser = i;
    const input = lastUser >= 0 ? String(messages[lastUser].content || '') : '';
    const results = collectResults(messages, lastUser + 1);
    const steps = results.length;
    const proj = boundProject(system);
    const plan = decide({ input, proj, results });
    const ctx = { proj, brd: 'v0.2' };
    // next 是「这一轮读到这些工具结果之后，下一步该做什么」；return 由 plan 自己判，
    // 模型不按剧本序号推进。MaxSteps 与后端 DefaultMaxToolSteps 同量级（8），
    // 超过就收尾，免得一份轮次里无限调工具。
    if (plan.next && steps < 14) {
      const call = plan.next;
      // 同一工具、同一参数已经成功调过：说明夹具对返回的判读有误，重复调用只会把账本写脏。
      // 这里直接收尾并把「为什么判重」写进正文，让人一眼看到夹具卡在哪一步（而不是悄悄重复）。
      const dup = results.find((r) => r.name === call.name && r.args && JSON.stringify(r.args) === call.arguments && ok(r.result));
      if (dup) {
        const text = `[夹具判重] ${call.name} 以同一参数已成功调用过，但没有从返回里推进下一步。返回原文：${String(JSON.stringify(dup.result)).slice(0, 400)}`;
        log('dup ' + call.name);
        reply(res, text);
        return;
      }
      log(`turn step=${steps + 1} name=${call.name} input=${JSON.stringify(input.slice(0, 50))}${plan.note ? ' note=' + JSON.stringify(plan.note.slice(0, 60)) : ''}`);
      reply(res, plan.note || '', 'tool_calls', [{
        id: 'call_' + (steps + 1) + '_' + Date.now(),
        type: 'function',
        function: { name: call.name, arguments: call.arguments },
      }]);
      return;
    }
    const final = plan.final
      ? (typeof plan.final === 'function' ? plan.final(ctx) : String(plan.final))
      : '本轮工具调用已达上限，先汇报到这里。';
    log(`final steps=${steps} input=${JSON.stringify(input.slice(0, 50))} out=${JSON.stringify(final.slice(0, 60))}`);
    reply(res, final);
  });
});

server.listen(PORT, '127.0.0.1', () => {
  log('fixture listening on ' + PORT);
  console.log('fixture listening on ' + PORT);
});
