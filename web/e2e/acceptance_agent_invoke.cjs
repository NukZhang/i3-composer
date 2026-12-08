// 用独立演示账本验证 Agent 发布、会话分流和实际执行。服务凭据由本次验收环境提供。
const assert = require('node:assert/strict');
const { mkdirSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const token = process.env.I3_AGENT_INVOKE_TOKEN;
const run = process.env.RUN_TAG || 'agent-invoke';
const shots = process.env.SHOTS;
const agent = 'dun-agent';
const root = '/api/agents/' + agent;
const auditPath = '/api/facts?pbc=@agent-invocations';
const evidence = (name, detail) => console.log('PASS ' + name + ' ' + JSON.stringify(detail));
const flow = (owner) => ({
  nodes: [
    { id: 'start', n: '接收会话', t: 'start', cfg: { vars: [['sessionId', 'string', '必填', '调用方']] } },
    { id: 'review', n: '转交', t: 'hitl', cfg: { who: owner, timeout: '1 小时' } },
    { id: 'end', n: '结束', t: 'end' },
  ],
  edges: [['start', 'review', ''], ['review', 'end', '']],
});

async function responseJSON(response, status) {
  const body = await response.text();
  assert.ok([status].flat().includes(response.status()), `${response.url()} 返回 ${response.status()}，预期 ${status}：${body.slice(0, 1000)}`);
  return JSON.parse(body);
}

(async () => {
  assert.ok(token, '请给服务和验收脚本配置本次专用 I3_AGENT_INVOKE_TOKEN');
  await requirePubsub(base);
  if (shots) mkdirSync(shots, { recursive: true });
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
  try {
    const page = await browser.newPage({ baseURL: base, viewport: { width: 1400, height: 1000 } });
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const get = async (path) => responseJSON(await page.request.get(path), 200);
    const post = async (path, data, code) => responseJSON(await page.request.post(path, { data }), code);
    const role = (role) => post('/api/role', { role }, 200);
    const auditRead = async (path, status = 200, credential = token) =>
      responseJSON(await page.request.get(path, {
        ...(credential ? { headers: { Authorization: 'Bearer ' + credential } } : {}),
      }), status);
    const invoke = async (sessionId, status = [200, 409], credential = token, target = root) =>
      responseJSON(await page.request.post(target + '/invoke', {
        data: { sessionId, input: { sessionId: '嵌套字段不能覆盖', customerText: '验收样例' } },
        ...(credential ? { headers: { Authorization: 'Bearer ' + credential } } : {}),
      }), status);
    const expect = async (session, route, owner, code) => {
      const actual = await invoke(session, owner ? 200 : 409);
      assert.equal(actual.route, route);
      assert.ok(actual.decisionSeq > 0);
      if (owner) {
        assert.equal(actual.output.who, owner);
        assert.equal(actual.output.sessionId, session);
        assert.equal(actual.escalated, true);
      } else {
        assert.equal(actual.output, undefined);
        assert.equal(actual.code, code);
        assert.equal(actual.fallback, 'caller');
      }
      return actual;
    };
    const register = async (owner) => {
      await role('DA');
      await responseJSON(await page.request.put(root + '/flow', { data: { flow: flow(owner) } }), 200);
      const built = await post(root + '/build', undefined, [200, 201]);
      await post(root + '/eval', { ver: built.ver, pass: 20, total: 20 }, 201);
      await role('SA');
      return post(root + '/publish', undefined, 202);
    };
    const initial = await get(root);
    assert.equal(initial.invokeEnabled, true);
    assert.equal(initial.traffic.candidate, undefined);
    const initialFacts = (await auditRead(auditPath)).facts.length;
    await role('DA');
    await invoke(run, 403, '');
    await invoke(run, 403, 'invalid-test-credential');
    await auditRead(auditPath, 403, '');
    assert.equal((await auditRead(auditPath)).facts.length, initialFacts);
    evidence('工作台角色和无效凭据不能调用或读取审计', { agent });

    const v1 = await register('旧版审核岗');
    const sessions = new Map();
    for (let i = 0; i < 50 && sessions.size !== 3; i++) {
      const session = `${run}-session-${i}`;
      const decision = await invoke(session);
      const group = decision.bucket < 10 ? 'low' : decision.bucket < 50 ? 'middle' : 'high';
      sessions.set(group, session);
    }
    assert.equal(sessions.size, 3);
    const low = sessions.get('low');
    const middle = sessions.get('middle');
    const high = sessions.get('high');
    const hit = await expect(low, 'canary', '旧版审核岗');
    const miss = await expect(middle, 'unrouted', '', 'AGENT_NOT_IN_ROLLOUT');
    const missAgain = await expect(middle, 'unrouted', '', 'AGENT_NOT_IN_ROLLOUT');
    assert.deepEqual([hit.version, hit.digest], [v1.ver, v1.digest]);
    assert.equal(miss.bucket, missAgain.bucket);
    evidence('首发 10% 命中真的执行，未命中 409 且交回调用方', { hit: hit.bucket, miss: miss.bucket,
      hitSeq: hit.decisionSeq, missSeq: miss.decisionSeq, version: hit.version, digest: hit.digest, publication: hit.publishSeq });

    await role('DA');
    await post(root + '/rollback', undefined, 202);
    const stopped = await expect(low, 'unrouted', '', 'AGENT_NOT_PUBLISHED');
    await role('SA');
    await post(root + '/publish', undefined, 202);
    await role('DA');
    // ISS-17 放量闸：候选版相对现行版没有改善（或没有数据）时不许扩量。
    await post(root + '/rollout', { pct: 50 }, 400);
    const shadow = (id, variant, outcome) => ({
      id, taskId: run + '-task', variant, outcome,
      evidence: outcome === 'passed' ? 'artifact:' + id : undefined,
      startedAt: '2026-12-08T10:00:00Z', finishedAt: '2026-12-08T10:00:01Z',
    });
    await post(root + '/shadow-runs', shadow(run + '-base-1', 'baseline', 'failed'), 201);
    await post(root + '/shadow-runs', shadow(run + '-cand-1', 'candidate', 'passed'), 201);
    const comparison = await get(root + '/shadow-comparison');
    assert.equal(comparison.verdict.verdict, 'improved');
    assert.equal(comparison.baseline.firstPass.passed, 0);
    assert.equal(comparison.candidate.firstPass.passed, 1);
    assert.equal(comparison.baseline.rework.count, 0);
    assert.equal(comparison.baseline.unknown.count, 0);
    assert.equal(comparison.baseline.interventions.count, 0);
    assert.ok(comparison.baseline.duration.averageMs > 0);
    evidence('五项指标并排可读，无改善时放量被拒、有改善后放行', {
      verdict: comparison.verdict.verdict, baseline: comparison.baseline.firstPass,
      candidate: comparison.candidate.firstPass, duration: comparison.baseline.duration.averageMs,
    });
    await post(root + '/rollout', { pct: 50 }, 202);
    const expandedLow = await expect(low, 'canary', '旧版审核岗');
    const expandedMid = await expect(middle, 'canary', '旧版审核岗');
    await expect(high, 'unrouted', '', 'AGENT_NOT_IN_ROLLOUT');
    assert.equal(expandedLow.bucket, hit.bucket);
    assert.equal(expandedMid.bucket, miss.bucket);
    assert.ok(expandedMid.policySeq > hit.policySeq);
    await post(root + '/rollout', { pct: 100 }, 202);
    const full = await expect(high, 'canary', '旧版审核岗');
    evidence('首发回滚后停止服务，重新发布按 10→50→100 扩围', { stoppedSeq: stopped.decisionSeq,
      fiftySeq: expandedMid.decisionSeq, hundredSeq: full.decisionSeq, buckets: [expandedLow.bucket, expandedMid.bucket, full.bucket] });

    await responseJSON(await page.request.put(root + '/flow', { data: { flow: flow('未发布草稿') } }), 200);
    const whileDraft = await expect(high, 'canary', '旧版审核岗');
    const v2 = await register('新版审核岗');
    const candidate = await expect(low, 'canary', '新版审核岗');
    const previous = await expect(high, 'previous', '旧版审核岗');
    assert.deepEqual([candidate.version, candidate.digest], [v2.ver, v2.digest]);
    assert.deepEqual([previous.version, previous.digest], [v1.ver, v1.digest]);
    assert.notEqual(candidate.digest, previous.digest);
    evidence('草稿与运行隔离，新版和旧版分别运行已发布内容', { draftSeq: whileDraft.decisionSeq,
      candidateSeq: candidate.decisionSeq, previousSeq: previous.decisionSeq, candidateVersion: candidate.version,
      previousVersion: previous.version, candidateDigest: candidate.digest, previousDigest: previous.digest });

    await page.goto('/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebtn.x').click();
    const name = (await get(root)).n;
    await page.locator('.agent-row').filter({ hasText: name }).click();
    await page.locator('.ptab').filter({ hasText: '发布' }).click();
    const card = page.locator('.card').filter({ has: page.getByRole('heading', { name: '发布 · 版本线', exact: true }) });
    await card.getByText(/invoke 按会话分流/).waitFor();
    assert.match(await card.innerText(), /上一发布版本/);
    if (shots) await card.screenshot({ path: join(shots, 'issue30-rollout.png'), animations: 'disabled' });
    await role('DA');
    const rolled = await post(root + '/rollback', undefined, 202);
    assert.equal(rolled.to, v1.ver);
    const restored = await expect(low, 'previous', '旧版审核岗');
    await expect(high, 'previous', '旧版审核岗');
    assert.equal(restored.digest, v1.digest);
    evidence('版本线显示候选与旧版，回滚后所有会话恢复旧版', { rollbackTo: rolled.to,
      restoredSeq: restored.decisionSeq, policySeq: restored.policySeq });

    const qa = '/api/agents/qa-agent';
    if (!(await get(qa)).traffic.candidate) {
      await role('SA');
      await post(qa + '/publish', undefined, 202);
    }
    await role('DA');
    // 同一个放量闸对 qa-agent 同样生效：先落一组有改善的影子对照，再按档扩量。
    if ((await get(qa)).traffic.percent < 100) {
      await post(qa + '/shadow-runs', { ...shadow(run + '-qa-base-1', 'baseline', 'failed'), taskId: run + '-qa-task' }, 201);
      await post(qa + '/shadow-runs', { ...shadow(run + '-qa-cand-1', 'candidate', 'passed'), taskId: run + '-qa-task' }, 201);
    }
    for (const pct of [50, 100]) {
      if ((await get(qa)).traffic.percent < pct) {
        await post(qa + '/rollout', { pct }, 202);
      }
    }
    const risk = await invoke('S-20261124-0912', 200, token, qa);
    assert.equal(risk.route, 'canary');
    assert.equal(risk.output.risk, 'high');
    assert.equal(risk.escalated, true);
    assert.ok(risk.output.hits.length > 0);
    evidence('已发布质检 Agent 命中合规规则并转人工', { decisionSeq: risk.decisionSeq, version: risk.version,
      risk: risk.output.risk, escalated: risk.escalated });

    const audit = await auditRead(auditPath + '&limit=100');
    for (const response of [hit, miss, stopped, expandedMid, full, candidate, previous, restored, risk]) {
      const fact = audit.facts.find(({ seq }) => seq === response.decisionSeq);
      assert.equal(fact?.type, 'agent.invoke.routed');
      assert.equal(fact.actor, 'agent-caller');
      for (const field of ['bucket', 'rollout', 'route', 'version', 'digest', 'policySeq', 'publishSeq', 'code']) {
        assert.equal(fact.decision[field], response[field], '账本字段 ' + field);
      }
      assert.equal(fact.decision.agentId, response.agentId);
      assert.equal(fact.decision.sessionId, undefined);
      assert.equal(fact.decision.input, undefined);
    }
    evidence('账本按序号核对选路、档位、发布版本和兜底原因', { verifiedDecisions: 9, latestSeq: risk.decisionSeq });
    console.log('SUMMARY Agent invoke 7/7');
  } finally {
    const cleanup = new AbortController();
    try {
      await Promise.race([browser.close(), delay(10_000, undefined, { signal: cleanup.signal })]);
    } finally {
      cleanup.abort();
    }
  }
})().then(() => process.exit(0), (error) => {
  console.error('FATAL', error);
  process.exit(1);
});
