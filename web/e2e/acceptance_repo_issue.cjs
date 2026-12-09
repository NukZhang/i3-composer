// 005 仓库即需求与交付来源的验收：绑定仓库 → 现状 → 同步 issue → AutoPR 交付与评审读回。
//
// 一根脚本覆盖 T023 / T033 / T046 三组场景，因为它们共用同一套前置（建凭据、建项目、绑假仓库），
// 拆成三份会把同一套布置写三遍；顺序也必须连着跑：后一组用前一组建好的项目与单元。
//
// 判据仍是账本事实（/api/projects、单元 facts、project.review.*），DOM 只核对「页面如实显示」。
// 假 GitLab 由脚本自己起（Node http.createServer），不依赖外网；按钮与文案都走真实页面。
//
// 用法：
//   BASE=http://127.0.0.1:9560 RUN_TAG=repo1 SHOTS=/tmp/shots node web/e2e/acceptance_repo_issue.cjs
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const http = require('node:http');
const { join } = require('node:path');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const BASE = process.env.BASE;
const RUN = (process.env.RUN_TAG || 'repo').slice(0, 16);
// 单元登记在主账本（units 日志不带 LEDGER_PREFIX 前缀），同一 app-id 上各轮共用。
// 所以单元 id 每轮必须新鲜：固定 id 会撞上上一轮留下的登记（「单元已存在」）。
const UNIQ = String(Date.now()).slice(-5);
const SHOTS = process.env.SHOTS || join(__dirname, '../../docs/selftest-005/shots');
const CHROME = process.env.CHROMIUM_PATH || undefined;

const results = [];
function check(name, ok, detail) {
  results.push({ name, ok: !!ok, detail });
  console.log((ok ? 'PASS ' : 'FAIL ') + name + (detail === undefined ? '' : ' :: ' + JSON.stringify(detail)));
}

// 假 GitLab：只实现验收使用的路由，数据由场景控制。
// 用 %2F 保留项目路径的转义形态——`URL.pathname` 会把 %2F 解成 /，路由匹配必须用原始串。
const gl = {
  defaultBranch: 'main',
  commits: ['a1'],
  issues: [],
  files: { 'go.mod': 'module demo\n\ngo 1.22\n', 'main.go': 'package main\n\nfunc main() {}\n' },
  tree: [{ path: 'go.mod', type: 'blob' }, { path: 'main.go', type: 'blob' }],
  mrs: {},
  nextIid: 1,
  createStatus: 201,
  commitsPosted: [],
  branches: {},
  reviewPosts: 0,
  metadataUnavailable: false,
  lostReply: false,
  listUnavailable: false,
  commitsUnavailable: false,
};
const ESC = '/api/v4/projects/group%2Fdemo';

function startFakeGitLab() {
  const server = http.createServer((req, res) => {
    const raw = req.url.split('?')[0];
    const send = (code, body) => {
      res.writeHead(code, { 'Content-Type': 'application/json' });
      res.end(body === undefined ? '' : JSON.stringify(body));
    };
    const readBody = (done) => {
      let body = '';
      req.on('data', (c) => { body += c; });
      req.on('end', () => done(body ? JSON.parse(body) : {}));
    };
    if (raw === '/__control') {
      return readBody((cmd) => {
        if (cmd.set) Object.assign(gl, cmd.set);
        if (cmd.mr) gl.mrs[cmd.mr.iid] = cmd.mr;
        send(200, { ok: true });
      });
    }
    if (raw === ESC) {
      if (gl.metadataUnavailable) return send(404, { message: 'Project Not Found' });
      return send(200, { default_branch: gl.defaultBranch, empty_repo: !gl.commits.length });
    }
    if (raw === ESC + '/repository/branches') {
      return send(200, gl.commits.length ? [{ name: gl.defaultBranch }] : []);
    }
    if (raw.startsWith(ESC + '/repository/branches/') && req.method === 'GET') {
      const branch = decodeURIComponent(raw.slice((ESC + '/repository/branches/').length));
      const sha = branch === gl.defaultBranch ? gl.commits.at(-1) : gl.branches[branch]?.sha;
      return sha ? send(200, { commit: { id: sha } }) : send(404, { message: 'Branch Not Found' });
    }
    if (raw === ESC + '/repository/commits' && req.method === 'GET') {
      if (gl.commitsUnavailable) return req.socket.destroy();
      const branch = new URL(req.url, 'http://localhost').searchParams.get('ref_name');
      if (branch && branch !== gl.defaultBranch) {
        const sha = gl.branches[branch]?.sha;
        return sha ? send(200, [{ id: sha }]) : send(404, undefined);
      }
      if (!gl.commits.length) return send(404, undefined);
      return send(200, [{ id: gl.commits[gl.commits.length - 1] }]);
    }
    if (raw === ESC + '/repository/tree') {
      if (!gl.commits.length) return send(404, undefined);
      return send(200, gl.tree);
    }
    if (raw.startsWith(ESC + '/repository/files/')) {
      const path = decodeURIComponent(raw.slice((ESC + '/repository/files/').length)).replace(/\/raw$/, '');
      const at = new URL(req.url, 'http://localhost').searchParams.get('ref');
      const snapshot = Object.values(gl.branches).find((branch) => branch.sha === at);
      const files = snapshot ? snapshot.files : gl.files;
      if (!(path in files)) return send(404, undefined);
      res.writeHead(200, { 'Content-Type': 'text/plain' });
      return res.end(files[path]);
    }
    if (raw === ESC + '/issues') return send(200, gl.issues);
    if (raw === ESC + '/repository/commits' && req.method === 'POST') {
      return readBody((body) => {
        const sha = 'c' + (gl.commitsPosted.length + 1) + 'e2e';
        gl.commitsPosted.push({ sha, body });
        gl.branches[body.branch] = {
          sha, files: Object.fromEntries(body.actions.map((action) => [action.file_path, action.content])),
        };
        send(201, { id: sha });
      });
    }
    if (raw === ESC + '/merge_requests' && req.method === 'GET') {
      if (gl.listUnavailable) return send(503, { message: 'list temporarily unavailable' });
      const query = new URL(req.url, 'http://localhost').searchParams;
      return send(200, Object.values(gl.mrs).filter((mr) =>
        mr.source_branch === query.get('source_branch') && mr.target_branch === query.get('target_branch')));
    }
    if (raw === ESC + '/merge_requests' && req.method === 'POST') {
      return readBody((body) => {
        gl.reviewPosts++;
        if (gl.createStatus !== 201) {
          send(gl.createStatus, { message: 'No commits between main and ' + (body.source_branch || '?') });
          return;
        }
        const iid = gl.nextIid++;
        gl.mrs[iid] = {
          iid, state: 'opened',
          source_project_id: 7, target_project_id: 7,
          web_url: 'http://127.0.0.1:' + server.address().port + '/gl/-/merge_requests/' + iid,
          ...body,
        };
        if (gl.lostReply) {
          gl.lostReply = false;
          gl.listUnavailable = true;
          req.socket.destroy();
          return;
        }
        send(201, gl.mrs[iid]);
      });
    }
    const m = raw.match(new RegExp(ESC + '/merge_requests/(\\d+)'));
    if (m && req.method === 'GET') {
      const mr = gl.mrs[m[1]];
      if (!mr) return send(404, undefined);
      return send(200, mr);
    }
    send(404, undefined);
  });
  return new Promise((resolve) => {
    server.listen(0, '127.0.0.1', () => resolve(server));
  });
}

(async () => {
  assert.ok(BASE, '请把 BASE 指向独立验收实例');
  await requirePubsub(BASE);
  mkdirSync(SHOTS, { recursive: true });
  const gitlab = await startFakeGitLab();
  const glBase = 'http://127.0.0.1:' + gitlab.address().port;
  const browser = await chromium.launch({ executablePath: CHROME });
  const page = await browser.newPage({ viewport: { width: 1440, height: 980 } });
  page.setDefaultTimeout(30000);
  // 先落到站点根，页面内 fetch('/api/…') 才有可解析的基地址（相对 URL 不能没有 origin）。
  await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
  await page.addInitScript(() => localStorage.setItem('i3-theme', 'light'));
  const api = (p, opts) => page.evaluate(async ([x, o]) => {
    const r = await fetch(x, o || {});
    return { code: r.status, body: await r.json().catch(() => null) };
  }, [p, opts]);
  const postJSON = (p, body, headers) => api(p, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json', ...(headers || {}) },
    body: JSON.stringify(body),
  });
  const role = async (r) => { await postJSON('/api/role', { role: r }); };
  const control = (cmd) => fetch(glBase + '/__control', {
    method: 'POST', headers: { 'Content-Type': 'application/json' }, body: JSON.stringify(cmd),
  });
  const shot = async (name) => {
    await page.screenshot({ path: join(SHOTS, name + '.png'), fullPage: false });
  };
  let shotOK = true;
  const safeShot = async (name) => {
    try {
      await shot(name);
    } catch (e) {
      shotOK = false;
      console.log('WARN 截图失败 ' + name + '：' + e.message);
    }
  };

  // 账本事实：项目账与单元账各读一次。返回的是原始事实，断言不经过页面。
  const facts = async (pbc) => (await api('/api/facts?pbc=' + encodeURIComponent(pbc))).body.facts || [];
  const last = async (pbc, type) => {
    const list = await facts(pbc);
    for (let i = list.length - 1; i >= 0; i--) if (list[i].type === type) return list[i];
    return null;
  };

  try {
    const deliveryEvidence = {};
    // 建凭据（SA），指向脚本自己起的假 GitLab。
    await role('SA');
    const cred = await postJSON('/api/integrations/git-credentials', {
      provider: 'gitlab', baseUrl: glBase, token: 'glpat-e2e-' + RUN,
    });
    check('SA 为假 GitLab 建凭据', cred.code === 201 && !!cred.body.id, cred.body);
    const credId = cred.body.id;

    // ---- 场景 1（T023）：绑已有仓库 → 现状依据的提交与假仓库一致 ----
    await role('PA');
    const proj = await postJSON('/api/projects', {
      id: undefined,
      name: '仓库来源 ' + RUN + '-' + UNIQ,
      repo: { provider: 'gitlab', repo: 'group/demo', branch: 'main', autoPr: true, credentialId: credId },
    }, { 'Idempotency-Key': RUN + UNIQ + '-proj' });
    check('绑定已有仓库后建项目即可读出现状', proj.code === 201 && proj.body.repoBaseline && proj.body.repoBaseline.commit === 'a1', proj.body);
    const pid = proj.body.id;
    const base = proj.body.repoBaseline;
    check('现状记录依据提交、文件数与目录', base.state === 'read' && base.commit === 'a1' && base.tree.files === 2, base.tree);
    check('现状识别技术栈', base.stack && base.stack.language === 'Go', base.stack);
    // 没有执行器或没有 *_test.go 时测试结论必须是 unknown + 原因，不许编造条数。
    check('测试判不了时给 unknown 与原因', base.test.result === 'unknown' && !!base.test.reason, base.test);
    check('现状落成一条 project.repo.baseline 事实', (await last('projects', 'project.repo.baseline'))?.payload?.commit === 'a1');

    // 外部推进 head → behind；重新读取后不再落后。
    await control({ set: { commits: ['a1', 'b2'] } });
    const behind = await api('/api/projects/' + pid + '/repo/baseline');
    check('外部推送后标明结论落后', behind.body.behind === true, behind.body);
    const reread = await api('/api/projects/' + pid + '/repo/baseline', { method: 'POST' });
    check('重新读取后依据新提交', reread.code === 200 && reread.body.baseline.commit === 'b2', reread.body && reread.body.baseline);

    // 空仓库：记录绑定但 state=empty，不写任何提交号。
    await control({ set: { commits: [] } });
    const emptyProj = await postJSON('/api/projects', {
      name: '空仓库 ' + RUN + '-' + UNIQ,
      repo: { provider: 'gitlab', repo: 'group/demo', branch: 'main', credentialId: credId },
    }, { 'Idempotency-Key': RUN + UNIQ + '-empty' });
    const emptyBase = emptyProj.body && emptyProj.body.repoBaseline;
    check('空仓库记 state=empty 且不编造提交', emptyBase && emptyBase.state === 'empty' && !emptyBase.commit, emptyBase);
    await control({ set: { commits: ['a1', 'b2'] } });

    const rebind = (repo, branch) => postJSON('/api/projects/' + pid + '/repo', {
      provider: 'gitlab', repo, branch, autoPr: true, credentialId: credId,
    });
    const missingRepo = await rebind('group/missing', 'main');
    check('不存在的仓库返回元信息错误', missingRepo.code === 502 && /读取仓库元信息.*HTTP 404/.test(missingRepo.body.error));
    const missingBranch = await rebind('group/demo', 'missing');
    check('非空仓库不存在的显式分支返回分支错误', missingBranch.code === 502 && /分支 missing.*HTTP 404/.test(missingBranch.body.error));
    const afterRefusedBind = await api('/api/projects/' + pid + '/repo/baseline');
    check('拒绝绑定后保留已有仓库和现状', afterRefusedBind.body.repo.repo === 'group/demo' && afterRefusedBind.body.baseline.commit === 'b2');
    await control({ set: { metadataUnavailable: true } });
    const unverifiable = await api('/api/projects/' + emptyProj.body.id + '/repo/baseline');
    check('已绑仓库失去访问时，旧空仓库结论不可用',
      unverifiable.code === 200 && unverifiable.body.baseline === null && unverifiable.body.behind === null
        && /HTTP 404/.test(unverifiable.body.checkedError));
    await page.reload({ waitUntil: 'domcontentloaded' });
    await page.locator(`.sidebar [data-proj="${emptyProj.body.id}"]`).click();
    const unavailablePanel = page.getByTestId('repo-flow-panel');
    await unavailablePanel.getByText('判不了仓库现状。', { exact: false }).waitFor();
    check('页面如实展示判不了，并隐藏未能核实的空仓库结论', await unavailablePanel.getByTestId('repo-baseline').count() === 0);
    await safeShot('00-repo-baseline-unavailable');
    await control({ set: { metadataUnavailable: false } });

    // ---- 场景 2/3/4（T033）：issue 就是需求池 ----
    await role('PA');
    const unit = await postJSON('/api/units', { id: 'ru' + RUN + UNIQ, name: '需求来源单元', kind: 'pbc', proj: pid });
    check('PA 在仓库项目下建交付单元', unit.code === 201, unit.body);
    const uid = 'ru' + RUN + UNIQ;

    // 三条：功能（无标签）、缺陷（bug 标签）、事故（GitLab issue_type=incident）。
    await control({ set: { issues: [
      { iid: 11, title: '支持批量导入', description: '', state: 'opened', updated_at: 'r11', labels: [], web_url: glBase + '/gl/-/issues/11' },
      { iid: 12, title: '导入后金额丢失', description: '复现步骤……', state: 'opened', updated_at: 'r12', labels: ['bug'], issue_type: 'issue', web_url: glBase + '/gl/-/issues/12' },
      { iid: 13, title: '导入服务中断', description: '', state: 'opened', updated_at: 'r13', labels: [], issue_type: 'incident', web_url: glBase + '/gl/-/issues/13' },
    ] } });
    // 同步是需求池写操作：ActBacklog 在 BA 身上（PA 只有 lock/generate/run）。
    await role('BA');
    const sync1 = await postJSON('/api/projects/' + pid + '/issues/sync', { unit: uid });
    check('同步读到三条 issue', sync1.code === 200 && sync1.body.read === 3 && sync1.body.created === 3, sync1.body);
    const items = (await api('/api/inbox')).body.items.filter((x) => x.pbc === uid);
    const byNum = new Map(items.map((x) => [x.source?.number, x]));
    check('三条工作项都带来源编号与链接',
      items.length === 3 && [...byNum.keys()].sort().join() === '11,12,13'
        && items.every((x) => x.source.kind === 'issue' && /^http/.test(x.source.url)),
      items.map((x) => [x.id, x.source]));
    // 类型：标签缺陷优先，GitLab 事故次之，缺省功能。
    check('bug 标签与 incident 都归缺陷，无标签归功能',
      byNum.get('12').type === 'defect' && byNum.get('13').type === 'defect' && byNum.get('11').type === 'feature',
      [...byNum.values()].map((x) => x.id + ':' + x.type));

    const createdFacts1 = (await facts(uid)).filter((f) => f.type === 'item.created').length;
    const sync2 = await postJSON('/api/projects/' + pid + '/issues/sync', { unit: uid });
    check('内容未变的二次同步不新增工作项', sync2.code === 200 && sync2.body.created === 0 && sync2.body.unchanged === 3, sync2.body);
    check('二次同步不产生多余 item.created 事实',
      (await facts(uid)).filter((f) => f.type === 'item.created').length === createdFacts1, createdFacts1);

    // 关闭缺陷 issue：来源状态更新，已有交付历史不改写。
    const bugItem = byNum.get('12');
    const bugRun = bugItem.run;
    await control({ set: { issues: gl.issues.map((x) => (x.iid === 12 ? { ...x, state: 'closed', updated_at: 'r12b' } : x)) } });
    const sync3 = await postJSON('/api/projects/' + pid + '/issues/sync', { unit: uid });
    check('关闭后同步只更新一条', sync3.code === 200 && sync3.body.updated === 1 && sync3.body.created === 0, sync3.body);
    const bugAfter = (await api('/api/inbox')).body.items.find((x) => x.pbc === uid && x.source?.number === '12');
    check('来源标为已关闭且交付历史不变',
      bugAfter.source.state === 'closed' && bugAfter.run === bugRun, { state: bugAfter.source.state, run: bugAfter.run });
    check('来源更新落成 item.source 事实', !!(await last(uid, 'item.source')));

    // ---- 页面：项目页的仓库卡片（T022/T032/T044 DOM 核对） ----
    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    // 现状读取是项目管理动作（PA），同步是需求池写动作（BA）：两段各用自己的角色。
    await page.locator('.rolebtn').filter({ hasText: 'PA' }).first().click();
    await page.locator('.sidebar .sb-ws').first().click().catch(() => {});
    await page.locator('.sidebar .trow.sub').filter({ hasText: '仓库来源 ' + RUN + '-' + UNIQ }).first().click();
    await page.locator('[data-testid="repo-flow-panel"]').waitFor();
    check('项目页挂出仓库卡片', await page.locator('[data-testid="repo-flow-panel"]').isVisible());
    check('卡片显示依据提交',
      (await page.locator('[data-testid="repo-baseline"]').textContent()).includes('b2'),
      await page.locator('[data-testid="repo-baseline"]').textContent());
    check('卡片显示测试判不了的原因',
      (await page.locator('[data-testid="repo-baseline-test"]').textContent()).includes('判不了'),
      await page.locator('[data-testid="repo-baseline-test"]').textContent());
    await page.locator('.rolebtn').filter({ hasText: 'BA' }).first().click();
    await page.locator('[data-testid="repo-flow-panel"] select').selectOption(uid);
    await page.locator('[data-testid="repo-sync-btn"]').click();
    await page.locator('[data-testid="repo-sync-result"]').waitFor();
    check('同步按钮给出结果摘要',
      /读到 3 条/.test(await page.locator('[data-testid="repo-sync-result"]').textContent()),
      await page.locator('[data-testid="repo-sync-result"]').textContent());
    // 需求池的来源列（#IL0Z6Z 的实现）：关闭的那条显示「来源已关闭」。
    const srcCell = page.locator('[data-testid="pool-source-' + bugAfter.id + '"]');
    await srcCell.waitFor();
    check('需求池来源列标出已关闭', (await srcCell.textContent()).includes('来源已关闭'), await srcCell.textContent());
    await safeShot('01-repo-flow-panel');

    // ---- 场景 5/6/7（T046）：AutoPR 交付分支与评审读回 ----
    // 走真实交付：BA 存 AT、建工作项；DA 发起；五步跑完；BA 判定验收；SA 打 tag。
    await role('BA');
    const at = await postJSON('/api/artifacts?pbc=' + uid, {
      artifact: 'at',
      text: '- AT-01 构建质量。Given 当前提交完成构建，When 查看质量报告，Then 机器测试全部通过且构建含 SHA-256 摘要',
    });
    const task = await postJSON('/api/tasks?pbc=' + uid, {
      title: '仓库来源单元 · 首次交付', type: 'feature', env: 'test', mode: 'fast',
      accept: ['当导入一条记录，则应生成幂等键且重复提交不重复入库'],
      data: ['import.record.amount'], acceptBy: 'BA 业务', complyBy: 'SA 系统',
    });
    check('BA 存验收标准并建工作项', at.code === 201 && task.code === 201, { at: at.code, task: task.code });
    await role('DA');
    const run = await api('/api/items/' + task.body.id + '/run?pbc=' + uid, { method: 'POST' });
    check('DA 发起交付', run.code === 202, run.body);
    const statePath = '/api/state?pbc=' + uid;
    const end = Date.now() + 240000;
    let st = null;
    while (Date.now() < end) {
      st = (await api(statePath)).body;
      const it = st && st.items && st.items[task.body.id];
      if (it && it.run === 'waiting' && it.step === 5) break;
      if (it && ['blocked', 'failed'].includes(it.run)) break;
      await page.waitForTimeout(1500);
    }
    const itemNow = st && st.items[task.body.id];
    check('五步跑完停在打 tag', itemNow?.run === 'waiting' && itemNow.step === 5, itemNow && { run: itemNow.run, step: itemNow.step });
    const head = st && st.commits[0];
    const committed = await last(uid, 'project.repo.committed');
    check('交付提交落到 i3/<unit>/<commit> 交付分支',
      !!committed && committed.payload.branch === 'i3/' + uid + '/' + head.no && committed.payload.delivery === true,
      committed && committed.payload);
    check('交付提交是从绑定分支分叉', committed.payload.base === 'main', committed.payload && committed.payload.base);
    check('假仓库收到了一次提交', gl.commitsPosted.length === 1, gl.commitsPosted.map((c) => c.body.branch));

    await role('BA');
    const verdict = await postJSON('/api/checks/AT-01/decide?pbc=' + uid, { st: 'pass', commit: head.no });
    check('BA 判定验收通过', verdict.code === 201, verdict.body);
    await role('SA');
    const tag = await api('/api/units/' + uid + '/tag', { method: 'POST' });
    check('SA 打 tag 成功', tag.code === 201 && !!tag.body.tag, tag.body);
    check('打 tag 后自动开评审并带回编号',
      !!tag.body.review && !!tag.body.review.number, tag.body && tag.body.review);
    const opened = await last(uid, 'project.review.opened');
    check('评审编号与链接落成 project.review.opened',
      !!opened && opened.payload.number === tag.body.review.number && /^http/.test(opened.payload.url),
      opened && opened.payload);
    const mr = gl.mrs[tag.body.review.number];
    check('仓库里的 MR 源分支是交付分支、目标分支是绑定分支',
      mr && mr.source_branch === 'i3/' + uid + '/' + head.no && mr.target_branch === 'main',
      mr && { source: mr.source_branch, target: mr.target_branch });
    const itemID = task.body.id;
    check('MR 描述列出工作项与测试证据',
      !!mr && mr.description.includes(itemID) && mr.description.includes('测试')
        && mr.description.includes(head.no) && mr.description.includes('digest'), mr && { title: mr.title });
    await safeShot('02-tag-review-opened');

    // 场景 6：合并后读回。假仓库把 MR 置 merged，页面刷新状态落 project.review.read。
    // 「刷新状态」读的是单元评审（ActPbc）：切回 PA 再刷新。
    await control({ mr: { ...mr, state: 'merged' } });
    await page.locator('.rolebtn').filter({ hasText: 'PA' }).first().click();
    await page.locator('[data-testid="unit-review"]').waitFor();
    await page.locator('[data-testid="repo-flow-panel"] select').selectOption(uid);
    await page.locator('[data-testid="review-refresh-btn"]').click();
    await page.locator('[data-testid="review-state"]').waitFor();
    check('读回合并状态并显示「已合并」',
      (await page.locator('[data-testid="review-state"]').textContent()).includes('已合并'),
      await page.locator('[data-testid="review-state"]').textContent());
    const read = await last(uid, 'project.review.read');
    check('合并状态落成 project.review.read', !!read && read.payload.state === 'merged', read && read.payload);
    check('评审编号可点开回仓库',
      (await page.locator('[data-testid="review-number"]').getAttribute('href')) === mr.web_url,
      await page.locator('[data-testid="review-number"]').getAttribute('href'));
    await safeShot('03-review-merged');

    // 场景 7：平台 422（分支保护/无差异）→ tag 仍在，多一条 review.failed，页面显示「评审未开成」。
    await control({ set: { createStatus: 422 } });
    await role('PA');
    const unit2 = await postJSON('/api/units', { id: 'rv' + RUN + UNIQ, name: '评审失败单元', kind: 'pbc', proj: pid });
    check('再建一个单元用于失败路径', unit2.code === 201, unit2.body);
    const uid2 = 'rv' + RUN + UNIQ;
    await role('BA');
    const at2 = await postJSON('/api/artifacts?pbc=' + uid2, {
      artifact: 'at',
      text: '- AT-01 构建质量。Given 当前提交完成构建，When 查看质量报告，Then 机器测试全部通过且构建含 SHA-256 摘要',
    });
    const task2 = await postJSON('/api/tasks?pbc=' + uid2, {
      title: '评审失败单元 · 首次交付', type: 'feature', env: 'test', mode: 'fast',
      accept: ['当提交一条记录，则应生成幂等键且重复提交不重复入库'],
      data: ['import.record.amount'], acceptBy: 'BA 业务', complyBy: 'SA 系统',
    });
    await role('DA');
    await api('/api/items/' + task2.body.id + '/run?pbc=' + uid2, { method: 'POST' });
    const end2 = Date.now() + 240000;
    let st2 = null;
    while (Date.now() < end2) {
      st2 = (await api('/api/state?pbc=' + uid2)).body;
      const it = st2 && st2.items && st2.items[task2.body.id];
      if ((it && it.run === 'waiting' && it.step === 5) || (it && ['blocked', 'failed'].includes(it.run))) break;
      await page.waitForTimeout(1500);
    }
    const head2 = st2 && st2.commits[0];
    await role('BA');
    const verdict2 = await postJSON('/api/checks/AT-01/decide?pbc=' + uid2, { st: 'pass', commit: head2.no });
    await role('SA');
    const tag2 = await api('/api/units/' + uid2 + '/tag', { method: 'POST' });
    check('评审失败时 tag 仍然成功', tag2.code === 201 && !!tag2.body.tag, tag2.body);
    check('失败原因原样带回（仓库原文）', !!tag2.body.reviewError && /No commits between/.test(tag2.body.reviewError), tag2.body.reviewError);
    check('账本同时有 tag.created 与 project.review.failed',
      !!(await last(uid2, 'tag.created')) && !!(await last(uid2, 'project.review.failed')),
      { tag: !!(await last(uid2, 'tag.created')), failed: !!(await last(uid2, 'project.review.failed')) });
    const autoStatus = await api('/api/units/' + uid2 + '/review');
    check('AutoPR 失败继续显示原有评审状态，无手动准备提示',
      autoStatus.body?.review?.failed && !autoStatus.body.preparation, autoStatus.body);

    await control({ set: { createStatus: 201 } });
    // 评审读取是 ActPbc（PA）：页面按会话权限决定是否能刷新。
    await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
    await page.locator('.rolebtn').filter({ hasText: 'PA' }).first().click();
    await page.locator('.sidebar .sb-ws').first().click().catch(() => {});
    await page.locator('.sidebar .trow.sub').filter({ hasText: '仓库来源 ' + RUN + '-' + UNIQ }).first().click();
    await page.locator('[data-testid="unit-review"]').waitFor();
    await page.locator('[data-testid="repo-flow-panel"] select').selectOption(uid2);
    await page.locator('[data-testid="review-refresh-btn"]').click();
    await page.locator('[data-testid="review-state"]').waitFor();
    check('失败评审在页面上显示「评审未开成」',
      (await page.locator('[data-testid="review-state"]').textContent()).includes('评审未开成')
        && (await page.locator('[data-testid="review-failed"]').textContent()).includes('No commits between'),
      await page.locator('[data-testid="review-state"]').textContent());
    await safeShot('04-review-failed');

    // FR-012：每种绑定状态都真实完成构建、验证和打 tag。仓库请求与账本分别取证。
    for (const mode of ['off', 'legacy', 'unbound']) {
      const unitID = mode + UNIQ;
      const projectName = '交付评审 ' + mode + ' ' + UNIQ;
      const binding = { provider: 'gitlab', repo: 'group/demo', branch: 'main', credentialId: credId };
      if (mode === 'off') binding.autoPr = false;
      await role('PA');
      const project = await postJSON('/api/projects', {
        name: projectName, ...(mode === 'unbound' ? {} : { repo: binding }),
      }, { 'Idempotency-Key': RUN + UNIQ + '-' + mode });
      assert.equal(project.code, 201, JSON.stringify(project.body));
      const unit = await postJSON('/api/units', { id: unitID, name: projectName, kind: 'pbc', proj: project.body.id });
      assert.equal(unit.code, 201, JSON.stringify(unit.body));
      await role('BA');
      const at = await postJSON('/api/artifacts?pbc=' + unitID, {
        artifact: 'at',
        text: '- AT-01 构建质量。Given 当前提交完成构建，When 查看质量报告，Then 机器测试全部通过且构建含 SHA-256 摘要',
      });
      const task = await postJSON('/api/tasks?pbc=' + unitID, {
        title: '交付评审 ' + mode, type: 'feature', env: 'test', mode: 'fast',
        accept: ['当导入一条记录，则应生成幂等键且重复提交不重复入库'],
        data: ['import.record.amount'], acceptBy: 'BA 业务', complyBy: 'SA 系统',
      });
      assert.equal(at.code, 201, JSON.stringify(at.body));
      assert.equal(task.code, 201, JSON.stringify(task.body));
      const before = { commits: gl.commitsPosted.length, reviews: gl.reviewPosts };
      await role('DA');
      const run = await api('/api/items/' + task.body.id + '/run?pbc=' + unitID, { method: 'POST' });
      assert.equal(run.code, 202, JSON.stringify(run.body));
      let state, item;
      const until = Date.now() + 120000;
      while (Date.now() < until) {
        state = (await api('/api/state?pbc=' + unitID)).body;
        item = state?.items?.[task.body.id];
        if ((item?.run === 'waiting' && item.step === 5) || ['blocked', 'failed'].includes(item?.run)) break;
        await page.waitForTimeout(1000);
      }
      const head = state?.commits?.[0];
      assert.ok(head, JSON.stringify(item));
      await role('BA');
      const decision = await postJSON('/api/checks/AT-01/decide?pbc=' + unitID, { st: 'pass', commit: head.no });
      assert.equal(decision.code, 201, JSON.stringify(decision.body));
      await role('SA');
      const tagged = await api('/api/units/' + unitID + '/tag', { method: 'POST' });
      const atTag = await facts(unitID);
      const counts = {
        commits: gl.commitsPosted.length - before.commits, reviews: gl.reviewPosts - before.reviews,
      };
      const evidenceTypes = ['build.succeeded', 'test.run', 'item.verified', 'project.repo.committed', 'tag.created',
        'project.review.failed', 'project.review.opened'];
      const result = deliveryEvidence[mode] = { atTag: atTag.filter((f) => evidenceTypes.includes(f.type)), counts };
      check(mode + ' 构建、验证及 tag 入池',
        item?.run === 'waiting' && item.step === 5 && /^sha256:/.test(head.digest)
        && state.test?.commit === head.no && state.test.total > 0 && state.test.pass === state.test.total
        && tagged.code === 201 && tagged.body.pooled && atTag.some((fact) => fact.type === 'tag.created'),
        { commit: head.no, digest: head.digest, pass: state.test?.pass, total: state.test?.total,
          tag: tagged.body.tag, error: tagged.body.error, run: item?.run });
      check(mode + ' 验证及打 tag 的仓库写入均为零',
        counts.commits === 0 && counts.reviews === 0 &&
        !atTag.some((fact) => fact.type === 'project.repo.committed' || fact.type.startsWith('project.review.')), counts);

      const reviewPath = '/api/units/' + unitID + '/review';
      const request = { tag: tagged.body.tag };
      if (mode === 'unbound') {
        const rejected = await postJSON(reviewPath, request);
        check('未绑定的手动评审说明前置', rejected.code === 400 && /还没有绑定/.test(rejected.body.error), rejected);
        continue;
      }
      const source = 'i3/' + unitID + '/' + head.no;
      const missingStatus = await api(reviewPath);
      result.missing = missingStatus.body;
      check(mode + ' 缺少交付分支时只读状态给出准备依据',
        missingStatus.code === 200 && missingStatus.body.tag === request.tag && missingStatus.body.commit === head.no &&
        missingStatus.body.preparation?.state === 'blocked' && /交付分支不存在/.test(missingStatus.body.preparation.reason) &&
        missingStatus.body.preparation.head === source && missingStatus.body.preparation.base === 'main' &&
        missingStatus.body.preparation.codeVersion === head.tree.code, missingStatus.body);
      if (mode === 'legacy') {
        const code = state.versions.code.find((version) => version.v === head.tree.code);
        await control({ set: { branches: { ...gl.branches, [source]: { sha: 'prepared-' + unitID, files: code.files } } } });
        const preparedStatus = await api(reviewPath);
        const opened = await postJSON(reviewPath, request);
        const records = await facts(unitID);
        result.preparation = { ready: preparedStatus.body.preparation };
        result.review = opened.body.review;
        result.afterReview = records.filter((f) => evidenceTypes.includes(f.type));
        result.remote = { commits: gl.commitsPosted.length - before.commits, reviews: gl.reviewPosts - before.reviews };
        check('旧绑定人工准备正确分支后可直接发起评审并记录',
          preparedStatus.body.preparation?.state === 'ready' && opened.code === 201 &&
          result.review?.head === source && result.review?.base === 'main' &&
          records.filter((fact) => fact.type === 'project.review.opened').length === 1 &&
          result.remote.commits === 0 && result.remote.reviews === 1, result.remote);
        continue;
      }

      await page.goto(BASE + '/', { waitUntil: 'domcontentloaded' });
      await page.locator('.rolebtn').filter({ hasText: 'SA' }).first().click();
      await page.locator('.sidebar .sb-ws').first().click().catch(() => {});
      await page.locator('.sidebar .trow.sub').filter({ hasText: projectName }).first().click();
      await page.locator('[data-testid="repo-sync-unit"]').selectOption(unitID);
      const prep = page.getByTestId('review-preparation');
      const openButton = page.getByTestId('review-open-btn');
      const refreshStatus = async (label) => {
        const [reply] = await Promise.all([
          page.waitForResponse((res) => new URL(res.url()).pathname === reviewPath && res.request().method() === 'GET'),
          page.getByTestId('review-refresh-btn').click(),
        ]);
        await prep.getByText(label, { exact: true }).waitFor();
        return (await reply.json()).preparation;
      };
      const clickReview = async () => {
        const [reply] = await Promise.all([
          page.waitForResponse((res) => new URL(res.url()).pathname === reviewPath && res.request().method() === 'POST'),
          openButton.click(),
        ]);
        return { code: reply.status(), body: await reply.json() };
      };
      await prep.getByText('交付分支待准备', { exact: true }).waitFor();
      const missingText = await prep.textContent();
      const sourceURL = await prep.getByRole('link', { name: '查看源码版本（JSON）' }).getAttribute('href');
      const sourceState = await api(sourceURL);
      const code = sourceState.body?.versions?.code?.find((version) => version.v === head.tree.code);
      check('未准备分支时禁用按钮，卡片含分支、tag、推送后刷新方式和实际源码版本入口',
        await openButton.isDisabled() && missingText.includes(source) && missingText.includes(request.tag) &&
        missingText.includes('刷新状态') && Object.keys(code?.files || {}).length > 0 &&
        gl.reviewPosts === before.reviews, { source, tag: request.tag, sourceURL });
      await prep.scrollIntoViewIfNeeded();
      await safeShot('05-manual-prepare');

      const deliver = async (sha, files) => control({ set: { branches: { ...gl.branches, [source]: { sha, files } } } });
      await deliver(gl.commits.at(-1), code.files);
      const same = await refreshStatus('交付分支待准备');
      check('交付分支与目标分支同头时仍不可发起',
        same?.state === 'blocked' && /同一提交/.test(same.reason) && await openButton.isDisabled(), same);
      const path = Object.keys(code.files).sort()[0];
      await deliver('wrong-' + unitID, { ...code.files, [path]: 'wrong source' });
      const wrong = await refreshStatus('交付分支待准备');
      check('交付分支的源文件版本错误时给出具体路径',
        wrong?.state === 'blocked' && wrong.reason.includes(path) && await openButton.isDisabled(), wrong);
      await control({ set: { commitsUnavailable: true } });
      const unavailable = await refreshStatus('判不了交付分支状态');
      await page.waitForFunction(() => {
        const open = document.querySelector('[data-testid="review-open-btn"]');
        const refresh = document.querySelector('[data-testid="review-refresh-btn"]');
        return open?.disabled === true && refresh?.disabled === false;
      });
      check('读取分支时断开连接，显示判不了且仍可刷新',
        unavailable?.state === 'unknown', unavailable);
      await safeShot('05b-manual-unknown');
      await control({ set: { commitsUnavailable: false } });
      // 模拟操作者在仓库准备好分支。i3 的手动动作只允许创建 MR。
      await deliver('prepared-' + unitID, code.files);
      const ready = await refreshStatus('交付分支已就绪');
      check('人工推送正确源码后恢复按钮，状态读取没有远端或账本写入',
        ready?.state === 'ready' && await openButton.isEnabled() &&
        (await facts(unitID)).length === atTag.length &&
        gl.commitsPosted.length === before.commits && gl.reviewPosts === before.reviews, ready);
      result.preparation = { same, wrong, unavailable, ready };
      await safeShot('05c-manual-ready');

      const rejected = await postJSON(reviewPath, { tag: 'wrong-tag' });
      assert.equal(rejected.code, 400);
      await control({ set: { lostReply: true } });
      const lost = await clickReview();
      check('平台已创建 MR 但丢应答且列表暂不可读，返回 502',
        lost.code === 502 && /暂无法核对/.test(lost.body.error) && gl.reviewPosts - before.reviews === 1, lost);
      const branches = { ...gl.branches };
      delete branches[source];
      await control({ set: { listUnavailable: false, branches } });
      const existing = await refreshStatus('平台已有本次交付的评审');
      check('即使源分支已删除，也能发现平台既有评审且等待人工登记',
        existing?.state === 'existing' && /登记已有评审/.test(await openButton.textContent()) &&
        !(await facts(unitID)).some((fact) => fact.type === 'project.review.opened'), existing);
      result.preparation.existing = existing;
      const recovered = await clickReview();
      await page.getByTestId('review-number').waitFor();
      check('已登记本次交付后显示评审编号', await openButton.count() === 0);
      const again = await postJSON(reviewPath, request);
      const after = await facts(unitID);
      const opened = after.filter((fact) => fact.type === 'project.review.opened');
      result.afterReview = after.filter((fact) => evidenceTypes.includes(fact.type));
      result.review = recovered.body.review;
      result.remote = { commits: gl.commitsPosted.length - before.commits, reviews: gl.reviewPosts - before.reviews,
        head: gl.mrs[recovered.body.review?.number]?.source_branch, base: gl.mrs[recovered.body.review?.number]?.target_branch };
      check('同 tag 重试核对远端后补记一条 opened，仓库提交为零，MR 只 POST 一次',
        recovered.code === 201 && again.code === 201 && result.review?.number === again.body.review?.number
        && opened.length === 1 && opened[0].payload.number === result.review?.number
        && result.remote.commits === 0 && result.remote.reviews === 1
        && result.remote.head === source && result.remote.base === 'main', result.remote);
      await page.locator('.rolebtn').filter({ hasText: 'PA' }).first().click();
      const replay = await postJSON(reviewPath, request);
      const afterReplay = await facts(unitID);
      check('PA 可重试手动评审，复用同一条事实', replay.code === 201 && afterReplay.length === after.length);
      await page.locator('[data-testid="review-refresh-btn"]').click();
      await page.locator('[data-testid="review-number"]').waitFor();
      await safeShot('06-manual-review');
    }
    writeFileSync(join(SHOTS, 'manual-delivery-facts.json'), JSON.stringify(deliveryEvidence, null, 2));
  } finally {
    // 证据落盘：账本事实与断言清单，报告引用它们而不是截图里的文字。
    writeFileSync(join(SHOTS, 'results-' + RUN + '.json'), JSON.stringify({
      results, facts: await facts('projects').catch(() => null),
    }, null, 2));
    await browser.close().catch(() => {});
    gitlab.close();
  }

  const failed = results.filter((r) => !r.ok);
  console.log('\n' + (results.length - failed.length) + '/' + results.length + ' 通过' + (shotOK ? '' : '（有截图失败）'));
  if (failed.length) {
    for (const f of failed) console.log('FAIL ' + f.name + ' :: ' + JSON.stringify(f.detail));
    process.exit(1);
  }
})().catch((e) => {
  console.error(e);
  process.exit(1);
});
