// 在隔离的验收账本上准备可锁定、可生成的真实 Backlog。
const assert = require('node:assert/strict');
const { mkdirSync, writeFileSync } = require('node:fs');
const { join } = require('node:path');
const { setTimeout: delay } = require('node:timers/promises');
const { chromium } = require('playwright');
const { requirePubsub } = require('./require_pubsub.cjs');

const base = process.env.BASE || 'http://127.0.0.1:8080';
const tag = (process.env.RUN_TAG || Date.now().toString(36)).replace(/[^a-z0-9]/gi, '').slice(0, 12).toLowerCase();
const shots = process.env.SHOTS;

// 被拒的请求要带着状态码与响应体一起抛出来：用例断言的是「拦下的理由」，只看状态码不够。
// Playwright 的 request 只在网络层失败时抛错，HTTP 4xx/5xx 照样返回响应，所以这里自己抛。
async function readJSON(response, expected) {
  const raw = await response.text();
  if (![expected].flat().includes(response.status())) {
    const error = new Error(`HTTP ${response.status()}，预期 ${expected}：${raw}`);
    error.status = response.status();
    error.body = raw;
    throw error;
  }
  return JSON.parse(raw);
}

async function withBacklog({ name, prd, at, prototype = '<!doctype html><h1>领料登记</h1>' }, run) {
  await requirePubsub(base);
  const browser = await chromium.launch({ executablePath: process.env.CHROMIUM_PATH });
  try {
    const page = await browser.newPage({ viewport: { width: 1440, height: 1024 } });
    page.setDefaultTimeout(30000);
    const projectName = `Backlog ${name} ${tag}`;
    const unit = `${name}-${tag}`;
    const panel = page.getByRole('region', { name: 'Backlog 草稿生成', exact: true });
    const request = async (method, path, data, expected = 200) =>
      readJSON(await page.request.fetch(new URL(path, base).href, { method, data }), expected);
    const upload = async (path, name, mimeType, text) => readJSON(await page.request.post(new URL(path, base).href, {
      multipart: { file: { name, mimeType, buffer: Buffer.from(text) } },
    }), 201);
    const role = async (name) => {
      const button = page.locator('.rolebar').getByRole('button', { name, exact: true });
      await button.click();
      await page.locator('.rolebar .rolebtn.on').and(button).waitFor();
      assert.equal((await request('GET', '/api/inbox')).role, name);
    };

    await page.goto(base);
    await role('PA');
    const { id: project } = await request('POST', '/api/projects', { name: projectName }, 201);
    // 隔离项目登记后才有真实项目 ID，专项用它构造单元级接口。
    request.project = project;
    request.unit = unit;
    await request('POST', '/api/units', { id: unit, name: '领料验收 PBC', proj: project, kind: 'pbc' }, 201);
    const unitPath = `/api/projects/${project}/units/${unit}`;
    const inputs = unitPath + '/backlog-inputs';
    const generations = unitPath + '/backlog-generations';
    const generationURL = (id) => generations + '/' + encodeURIComponent(id);
    // PRD 归 PA 写（#143 把 prd 拆成独立动作，#178 起 PA 专写 PRD），AT 归 BA，AD 归 PA。
    const updatePRD = async (prd) => {
      await role('PA');
      await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'prd', text: prd }, 201);
    };
    await updatePRD(prd);
    // BRD 走项目级草稿（BA 上传 .md）：上传只落草稿，保存才成版本。
    // 夹具第一版漏了「保存」这一步，五类输入里的 brd 一直是空的，锁输入永远不就绪。
    await role('BA');
    await upload('/api/projects/' + project + '/brd/uploads', 'brd.md', 'text/markdown', '# 仓库领料\n追踪库存。');
    await request('POST', '/api/brd?proj=' + project, { text: '# 仓库领料\n追踪库存。', note: '验收夹具上传 BRD' }, 201);
    await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'at', text: at }, 201);
    await role('PA');
    await request('POST', '/api/artifacts?pbc=' + unit, { artifact: 'ad', text: '# 领料设计\n保留领料单号。' }, 201);
    await upload('/api/prototype-deliveries?pbc=' + unit, 'prototype.html', 'text/html', prototype);

    // 锁输入偶发 409「账本自读入后已更新」是可重试的（读与写之间又有事实落链），
    // 重读前置检查再锁一次；两次都不过就是真问题，交给断言报出来。
    const lock = async () => {
      for (let i = 0; i < 5; i++) {
        const check = await request('GET', inputs);
        assert.equal(check.ready, true, JSON.stringify(check));
        try {
          return await request('POST', inputs, { token: check.token }, 201);
        } catch (error) {
          if (error.status !== 409 || i === 4) throw error;
          await delay(300);
        }
      }
    };
    const readGeneration = (id) => request('GET', generationURL(id));
    const waitGeneration = async (id) => {
      for (let i = 0; i < 150; i++) {
        const detail = await readGeneration(id);
        if (['generated', 'failed'].includes(detail.status)) return detail;
        await delay(400);
      }
      assert.fail(`等待生成终态超时 ${id}`);
    };
    const generate = async (snapshot) => request('POST', generations, {
      snapshotSeq: snapshot.seq, snapshotHash: snapshot.hash,
    }, [200, 201, 202]);
    // 从工作台走到本单元的 Backlog 面板。
    //
    // 面板挂在一串前置条件后面：BA/PA 视角（页签自己的门禁见 PlanView 的 canReadBacklog）、
    // 工作空间展开、项目被选中、当前单元是 pbc 且属于该项目。
    // 逐条「点一下再等一等」很容易点到别处：工作空间标题是开关，项目行按名字匹配会点到同名的旧项目，
    // 单元行只在它的项目被选中时才会出现在侧栏。所以每一步都点自己账本里那个 id，点不到就重来。
    const tab = () => page.locator('.ptabs').getByRole('button', { name: 'Backlog', exact: true });
    const sidebar = page.locator('.sidebar');
    const open = async () => {
      const projectRow = sidebar.locator(`[data-proj="${project}"]`);
      const unitRow = sidebar.locator(`[data-unit="${unit}"]`);
      const deadline = Date.now() + 30000;
      while (Date.now() < deadline) {
        await page.goto(base);
        // 侧栏按工作空间折叠，标题是开关：只在项目行不在了才点一次。
        if (!(await projectRow.count())) {
          await sidebar.locator('.sb-ws').first().click().catch(() => {});
        }
        if ((await projectRow.count()) && (await projectRow.first().isVisible())) {
          await projectRow.first().click();
        }
        await page.waitForTimeout(200);
        if ((await unitRow.count()) && (await unitRow.first().isVisible())) break;
      }
      // 还找不到就是这轮投影里真的没有它（例如角色视角看不到），把现场留下来。
      assert.ok(await unitRow.count(), `侧栏里找不到单元 ${unit}（项目 ${project}）`);
      await unitRow.first().click();
      await tab().waitFor();
      await tab().click();
      await panel.waitFor();
    };
    const openGeneration = (id) => panel.getByRole('table', { name: '生成历史', exact: true }).getByRole('button', { name: id, exact: true }).click();
    const facts = async (ledger = unit) => (await request('GET', '/api/facts?pbc=' + ledger)).facts;
    const screenshot = async (locator, file) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      await page.locator('#toast .tst').first().waitFor({ state: 'hidden' });
      await locator.screenshot({ path: join(shots, file), animations: 'disabled' });
    };
    const saveFacts = (data) => {
      if (!shots) return;
      mkdirSync(shots, { recursive: true });
      writeFileSync(join(shots, 'facts.json'), JSON.stringify({ project, unit, ...data }, null, 2) + '\n');
    };
    // 用例要拼单元级路径（如 backlog-ref、backlog-generations）时不必自己再拼一次项目与单元 id。
    // 必须在这一次请求之后挂：project / unit 是上面请求回来的，提前挂会读到未初始化的变量。
    request.project = project;
    request.unit = unit;
    // 目标地址也挂上：用例里偶尔要走 page.request 直连（拿状态码与响应体），
    // 不该为这一个地址再单独解构一个 BASE 变量。
    request.base = base;
    await run({
      page, panel, role, updatePRD, request, lock, generate, generationURL, generations,
      waitGeneration, readGeneration, open, openGeneration, facts, screenshot, saveFacts, base,
    });
  } catch (error) {
    // 失败时把现场带出来：Playwright 抛出的通常是请求日志，真正的响应体在错误链上，
    // 不展开就只剩一句「HTTP 400」看不出是哪一步。
    console.error('FIXTURE-ERR', error && error.message, error && error.cause && error.cause.message);
    throw error;
  } finally {
    await browser.close();
  }
}

module.exports = { withBacklog, readJSON };
