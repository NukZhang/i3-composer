// IL14F9：在独立 BFF / Dapr / Redis 内验收，GitLab 的元数据、Issue 和原文均来自回环夹具。
// BASE、PEER_BASE 为两个修复版，LEGACY_BASE 为旧版，三者共用隔离账本及会话、凭据密钥。
// DAPR_HTTP_ENDPOINT 为 BASE 对应的 sidecar，LEDGER_PREFIX 为实际账本前缀，SHOTS 为证据目录。
const assert = require('node:assert/strict');
const { randomBytes } = require('node:crypto');
const { mkdirSync, writeFileSync } = require('node:fs');
const { createServer } = require('node:http');
const { join } = require('node:path');
const { isDeepStrictEqual } = require('node:util');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const repo = 'group/body-fixture';
const missing = '正文缺失';
const normalBody = '第一行：保存导入记录。\n第二行：保留正文原样。';
const fixtures = [
  { iid: 11, title: '空正文 Issue ' + '长'.repeat(80), description: '', labels: [] },
  { iid: 12, title: '仅空白 Issue', description: ' \t\r\n\u3000', labels: ['bug'] },
  { iid: 13, title: '非空正文 Issue', description: normalBody, labels: [] },
];

function localEndpoint(name) {
  assert.ok(process.env[name], `请配置 ${name}`);
  const endpoint = new URL(process.env[name]);
  assert.equal(endpoint.protocol, 'http:');
  assert.equal(endpoint.hostname, '127.0.0.1', `${name} 必须指向本机验收实例`);
  return endpoint;
}

async function fakeGitLab(issues, requests) {
  const root = '/api/v4/projects/' + encodeURIComponent(repo);
  let pairedReads;
  const sendJSON = (res, status, payload) => {
    res.writeHead(status, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify(payload));
  };
  const server = createServer((req, res) => {
    const path = req.url.split('?')[0];
    requests.push({ method: req.method, path });
    if (req.method !== 'GET') {
      res.writeHead(405);
      return res.end();
    }
    const source = issues.find((row) => new URL(row.web_url).pathname === path);
    if (source) {
      res.writeHead(200, { 'Content-Type': 'text/plain; charset=utf-8' });
      return res.end(source.description);
    }
    if (path === root + '/issues' && pairedReads) {
      // 等两台 BFF 都开始读对端，再同时给出同一份来源快照。
      pairedReads.push(res);
      if (pairedReads.length === 2) {
        for (const waiting of pairedReads) sendJSON(waiting, 200, issues);
        pairedReads = undefined;
      }
      return;
    }
    const payload = {
      [root]: { default_branch: 'main' },
      [root + '/repository/commits']: [{ id: 'body-fixture-head' }],
      [root + '/repository/tree']: [],
      [root + '/issues']: issues,
    }[path];
    sendJSON(res, payload ? 200 : 404, payload ?? { message: 'not found' });
  });
  await new Promise((resolve) => server.listen(0, '127.0.0.1', resolve));
  return { server, pairIssueReads: () => { pairedReads = []; } };
}

async function readLedger(dapr, prefix, unit) {
  // /api/facts 将嵌套 source 折叠。直接读隔离 sidecar 上由 head 引用的事实，核对持久快照。
  const read = async (suffix) => {
    const key = `${prefix}log:${unit}:${suffix}`;
    const endpoint = new URL('/v1.0/state/statestore/' + encodeURIComponent(key), dapr);
    const response = await fetch(endpoint, { signal: AbortSignal.timeout(5000) });
    assert.equal(response.status, 200, `状态读取 ${key}`);
    return response.json();
  };
  const head = await read('head');
  const facts = [];
  let hash = head.hash;
  for (let seq = head.seq; seq > 0; seq--) {
    const key = String(seq).padStart(8, '0') + ':' + hash.replace(/^sha256:/, '').slice(0, 16);
    const fact = await read(key);
    assert.equal(fact.seq, seq);
    assert.equal(fact.hash, hash);
    facts.unshift(fact);
    hash = fact.prev;
  }
  assert.equal(hash, '');
  return { head, facts };
}

async function main() {
  const base = localEndpoint('BASE');
  const peer = localEndpoint('PEER_BASE');
  const legacy = localEndpoint('LEGACY_BASE');
  const dapr = localEndpoint('DAPR_HTTP_ENDPOINT');
  const prefix = process.env.LEDGER_PREFIX;
  const shots = process.env.SHOTS;
  assert.ok(prefix && shots, '请配置隔离的 LEDGER_PREFIX 和证据目录 SHOTS');
  await Promise.all([base, peer, legacy].map(requirePubsub));
  mkdirSync(shots, { recursive: true });

  const checks = [];
  const requests = [];
  const issues = fixtures.map((row) => ({ ...row, state: 'opened', updated_at: `r${row.iid}` }));
  const evidence = { unit: '', issues: {}, rounds: {}, checks, requests };
  const check = (name, actual, expected) => {
    const ok = isDeepStrictEqual(actual, expected);
    checks.push({ name, ok, actual: actual ?? null, expected: expected ?? null });
    console.log(`${ok ? 'PASS' : 'FAIL'} ${name}`);
  };
  const { server, pairIssueReads } = await fakeGitLab(issues, requests);
  const gitlab = `http://127.0.0.1:${server.address().port}`;
  for (const issue of issues) issue.web_url = `${gitlab}/${repo}/-/issues/${issue.iid}`;
  evidence.issues = structuredClone(issues);
  let browser;
  try {
    browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH || undefined });
    const page = await browser.newPage({ viewport: { width: 1440, height: 980 } });
    page.setDefaultTimeout(15000);
    await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
    const api = async (path, data, status = 200, endpoint = base) => {
      const url = new URL(path, endpoint).href;
      const result = data === undefined ? await page.request.get(url) : await page.request.post(url, { data });
      assert.equal(result.status(), status, `${path} ${await result.text()}`);
      return result.json();
    };
    const role = (name) => api('/api/role', { role: name });
    await role('SA');
    const cred = await api('/api/integrations/git-credentials', {
      provider: 'gitlab', baseUrl: gitlab, token: 'glpat-il14f9-fixture',
    }, 201);

    const run = randomBytes(4).toString('hex');
    const unit = evidence.unit = `body-${run}`;
    const projectName = `正文来源 ${run}`;
    await role('PA');
    const project = await api('/api/projects', {
      name: projectName,
      repo: { provider: 'gitlab', repo, branch: 'main', credentialId: cred.id, autoPr: false },
    }, 201);
    await api('/api/units', { id: unit, name: '正文验收单元', kind: 'pbc', proj: project.id }, 201);
    await role('BA');
    const sync = (endpoint = base) => api(`/api/projects/${project.id}/issues/sync`, { unit }, 200, endpoint);
    const raceSync = () => {
      pairIssueReads();
      return Promise.all([sync(), sync(peer)]);
    };
    const counters = ({ read, created, updated, unchanged }) => [read, created, updated, unchanged];
    const sumCounters = (replies) => replies.map(counters).reduce((a, b) => a.map((value, index) => value + b[index]));
    const stableItems = (reply) => reply.items.map(({ existing, ...item }) => item);
    const concurrentCreate = await raceSync();
    const [first, peerFirst] = concurrentCreate;
    evidence.rounds.concurrentCreate = concurrentCreate;
    check('两个 BFF 并发首读合计各建一次', sumCounters(concurrentCreate), [6, 3, 0, 3]);
    check('两个 BFF 返回同一批工作项及来源', stableItems(first), stableItems(peerFirst));
    const ids = new Map(first.items.map(({ number, id }) => [Number(number), id]));
    assert.equal(new Set(ids.values()).size, issues.length);

    const openProject = async () => {
      await page.goto(base.href, { waitUntil: 'domcontentloaded' });
      await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).click();
      await page.getByTestId('repo-flow-panel').waitFor();
    };
    const ledger = () => readLedger(dapr, prefix, unit);
    const inspect = async (round, response, changed, examined = issues, fromLegacy = false) => {
      const persisted = await ledger();
      const inbox = (await api('/api/inbox')).items.filter(({ pbc }) => pbc === unit);
      const itemFacts = (await api('/api/facts?pbc=' + unit)).facts;
      const views = [];
      evidence.rounds[round] = { response, persisted, inbox, itemFacts, views };
      await openProject();
      await page.getByTestId('pool-source-' + ids.get(11)).waitFor();
      const poolHeading = page.getByRole('heading', { name: '需求池 · 工作项', exact: true });
      const pool = page.locator('.card').filter({ has: poolHeading });
      await pool.screenshot({ path: join(shots, `${round}-pool.png`) });

      for (const issue of examined) {
        const id = ids.get(issue.iid);
        const title = [...issue.title].slice(0, 80).join('');
        const number = String(issue.iid);
        const reason = fromLegacy ? undefined : (issue.description.trim() ? '' : missing);
        const reply = response.items.find((item) => item.number === number);
        const snapshot = persisted.facts.findLast((fact) => fact.payload.id === id);
        const row = inbox.find((item) => item.id === id);
        const detail = await api(`/api/items/${id}?pbc=${unit}`);
        const name = `${round} #${number}`;
        check(`${name} 回执保留编号、原始标题和 URL`, [reply.id, reply.title, reply.url], [id, issue.title, issue.web_url]);
        check(`${name} 回执正文状态`, reply.reason, reason);
        check(`${name} 持久事实类型`, snapshot.type, changed.has(issue.iid) ? 'item.source' : 'item.created');
        const source = snapshot.payload.source;
        check(`${name} 事实保留来源快照`, [source.kind, source.provider, source.repo, source.number, source.title, source.url, source.revision],
          ['issue', 'gitlab', repo, number, issue.title, issue.web_url, issue.updated_at]);
        check(`${name} 事实正文状态`, source.reason, reason);
        check(`${name} 投影保留标题上限、分类及原链接`, [row.t, row.type, row.source.number, row.source.url],
          [title, issue.labels.length ? 'defect' : 'feature', number, issue.web_url]);
        check(`${name} 列表正文状态`, row.source.reason, reason);
        check(`${name} 详情与列表使用同一来源摘要`, detail.item.source, row.source);

        const cell = page.getByTestId('pool-source-' + id);
        const itemRow = page.locator('tr').filter({ has: cell });
        const link = cell.getByRole('link', { name: '#' + number, exact: true });
        const poolText = await itemRow.innerText();
        const linkURL = await link.getAttribute('href');
        check(`${name} 需求池正文提示`, poolText.includes(missing), reason === missing);
        check(`${name} 需求池链接`, linkURL, issue.web_url);
        if (issue.iid === 13 && round === 'initial') {
          const popupReady = page.waitForEvent('popup');
          await link.click();
          const popup = await popupReady;
          check(`${name} 源站普通正文原样可读`, await popup.locator('pre').textContent(), issue.description);
          await popup.close();
        }

        await itemRow.locator('td').nth(1).click();
        const heading = page.getByRole('heading', { name: `${id} · ${title}`, exact: true });
        const factsHeading = page.getByRole('heading', { name: '这条工作项的账本事实', exact: true });
        await factsHeading.locator('..').getByText(`${detail.facts.length} 条`, { exact: true }).waitFor();
        await heading.scrollIntoViewIfNeeded();
        const detailSource = page.getByTestId('item-issue-source');
        const detailLinkURL = await detailSource.getByRole('link', { name: '#' + number, exact: true }).getAttribute('href');
        const detailMarker = await detailSource.getByText(missing, { exact: true }).isVisible();
        check(`${name} 工作项链接`, detailLinkURL, issue.web_url);
        check(`${name} 工作项正文提示`, detailMarker, reason === missing);
        await page.screenshot({ path: join(shots, `${round}-item-${number}.png`) });
        views.push({ number, poolText, linkURL, detail, detailLinkURL, detailMarker });
        await page.getByRole('button', { name: '回到需求池' }).click();
        await cell.waitFor();
      }
      check(`${round} 列表和同步回执保持正文摘要契约`,
        normalBody.split('\n').some((line) => JSON.stringify({ inbox, itemFacts, response }).includes(line)), false);
      return persisted;
    };

    const initial = await inspect('initial', first, new Set());
    const retry = await sync();
    evidence.rounds.retry = { response: retry, persisted: await ledger() };
    check('同 revision 重试仅返回 unchanged', counters(retry), [3, 0, 0, 3]);
    check('重试保留 ID 与逐条同步结果', stableItems(retry), stableItems(first));
    check('重试不追加或改写事实', evidence.rounds.retry.persisted, initial);

    issues[0].description = '后补的原始说明。';
    issues[2].description = ' \n\u3000';
    evidence.updatedIssues = structuredClone(issues);
    const updated = await sync();
    check('同 revision 补正文和改空均只更新来源', counters(updated), [3, 0, 2, 1]);
    const final = await inspect('updated', updated, new Set([11, 13]));
    check('修订保留三条原始创建事实', final.facts.slice(0, initial.facts.length), initial.facts);
    const updatedRetry = await sync();
    evidence.rounds.updatedRetry = { response: updatedRetry, persisted: await ledger() };
    check('修订后同 revision 再读仍稳定', counters(updatedRetry), [3, 0, 0, 3]);
    check('修订后重试不追加事实', evidence.rounds.updatedRetry.persisted, final);

    const legacyIssues = [
      { iid: 14, title: '旧事实空正文 Issue', description: '' },
      { iid: 15, title: '旧事实非空正文 Issue', description: normalBody },
    ].map((row) => ({ ...row, state: 'opened', updated_at: `r${row.iid}`, labels: [], web_url: `${gitlab}/${repo}/-/issues/${row.iid}` }));
    issues.push(...legacyIssues);
    evidence.legacyIssues = structuredClone(legacyIssues);
    const old = await sync(legacy);
    check('旧版创建两条无正文状态的事实', counters(old), [5, 2, 0, 3]);
    check('旧版同步仍命中先前的三个编号', old.items.slice(0, 3).map(({ id }) => id), [...ids.values()]);
    for (const item of old.items) ids.set(Number(item.number), item.id);
    check('旧版新增条目使用独立编号', new Set(ids.values()).size, issues.length);
    const beforeUpgrade = await inspect('legacy', old, new Set(), legacyIssues, true);
    const upgraded = await raceSync();
    evidence.rounds.concurrentUpgrade = upgraded;
    check('并发实读同 revision 的旧事实合计各更新一次', sumCounters(upgraded), [10, 0, 2, 8]);
    check('并发更新返回相同工作项及来源', stableItems(upgraded[0]), stableItems(upgraded[1]));
    const afterUpgrade = await inspect('upgraded', upgraded[0], new Set([14, 15]), legacyIssues);
    check('补齐状态的两条追加保留编号、revision 和全部原事实',
      [afterUpgrade.head.seq - beforeUpgrade.head.seq, afterUpgrade.facts.slice(0, beforeUpgrade.facts.length)],
      [2, beforeUpgrade.facts]);
    const upgradeRetry = await raceSync();
    evidence.rounds.upgradeRetry = { responses: upgradeRetry, persisted: await ledger() };
    check('两个 BFF 对同一已确认 revision 的重试均无更新', sumCounters(upgradeRetry), [10, 0, 0, 10]);
    check('并发重试保持事实序号和哈希', evidence.rounds.upgradeRetry.persisted, afterUpgrade);
    check('假 GitLab 只接收读取请求', requests.every(({ method }) => method === 'GET'), true);
  } finally {
    writeFileSync(join(shots, 'issue-body-results.json'), JSON.stringify(evidence, null, 2) + '\n');
    if (browser) await browser.close();
    await new Promise((resolve) => server.close(resolve));
  }
  const failed = checks.filter(({ ok }) => !ok).length;
  console.log(`${checks.length - failed}/${checks.length} PASS`);
  if (failed) process.exitCode = 1;
}

main().catch((error) => {
  console.error(error);
  process.exitCode = 1;
});
