const assert = require('node:assert/strict');
const crypto = require('node:crypto');
const fs = require('node:fs');

async function main() {
  const base = process.env.BASE;
  let session;
  const hash = data => crypto.createHash('sha256').update(data).digest('hex');
  async function call(path, code, init = {}) {
    const headers = { ...init.headers, ...(session ? { Cookie: session } : {}) };
    const res = await fetch(base + path, { ...init, headers });
    if (res.status !== code) {
      assert.fail(path + ': ' + res.status + ', expected ' + code + ' ' + (await res.text()).slice(0, 300));
    }
    return res;
  }
  async function post(path, code, body) {
    return call(path, code, { method: 'POST', headers: { 'content-type': 'application/json' }, body: JSON.stringify(body) });
  }
  async function role(name) {
    session = (await post('/api/role', 200, { role: name })).headers.get('set-cookie').split(';')[0];
  }
  await role('PA');
  const { id } = await (await post('/api/projects', 201, { name: 'BRD 大小上限 ' + process.env.RUN_TAG })).json();
  await role('BA');

  const fileLimit = 1 << 20;
  const original = '\uFEFF# BRD\r\n' + '<'.repeat(fileLimit - Buffer.byteLength('\uFEFF# BRD\r\n'));
  const editable = original.replace(/^\uFEFF/, '');
  const api = '/api/projects/' + id + '/brd';
  const latest = '/api/brd?proj=' + id;
  const body = new FormData();
  body.set('file', new Blob([original], { type: 'text/markdown' }), 'extreme.md');
  const uploaded = await (await call(api + '/uploads', 201, { method: 'POST', body })).json();
  assert.equal(uploaded.v, 'v0.1');
  console.log('PASS 真实 Dapr 接受恰好 1 MiB 的 Markdown');
  assert.equal((await (await call(latest, 200)).json()).text, editable);
  const raw = Buffer.from(await (await call(api + '/versions/v0.1/original', 200)).arrayBuffer());
  assert.equal(hash(raw), hash(original));
  console.log('PASS 独立读取首版原件，SHA-256 与上传内容一致');

  const savedPrefix = '# 编辑后 "BRD"\n';
  const savedText = savedPrefix + '<'.repeat(fileLimit - Buffer.byteLength(savedPrefix));
  const saved = await (await post(latest, 201, { text: savedText })).json();
  assert.equal(saved.v, 'v0.2');
  assert.equal((await (await call(latest, 200)).json()).text, savedText);
  console.log('PASS JSON 请求和事实均能保存恰好 1 MiB 的编辑正文');
  await post(latest, 413, { text: savedText + 'x' });
  const after = await (await call(latest, 200)).json();
  assert.equal(after.v, 'v0.2');
  assert.equal(after.versions.length, 2);
  console.log('PASS 超限保存被拒绝，账本版本不变');
  fs.writeFileSync(process.env.I3_EVIDENCE_DIR + '/brd-limit.facts.json', JSON.stringify({
    project: id, upload: { version: uploaded.v, bytes: raw.length, sha256: hash(raw) },
    save: { version: saved.v, bytes: Buffer.byteLength(after.text), sha256: hash(after.text) },
    versionsAfterRejectedSave: after.versions.map(v => ({ version: v.v, status: v.st, actor: v.by }))
  }, null, 2) + '\n');
  console.log('SUMMARY 4/4 passed');
}

main().catch(error => { console.error(error); process.exitCode = 1; });
