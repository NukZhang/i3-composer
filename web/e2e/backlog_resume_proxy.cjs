// 只在本地专项的专用 Compose 网络中模拟调度与查询失联。
const assert = require('node:assert/strict');
const fs = require('node:fs');
const http = require('node:http');
const path = require('node:path');

const { I3_RESUME_PROJECT: project, I3_RESUME_APP: appAddress } = process.env;
assert.match(project, /^i3-gitlab-issue-15-[a-z]-special$/);
assert.match(appAddress, /^10\.245\.224\.\d{1,3}:8080$/);
const control = '/resume-control';
const commands = new Set(['block-start', 'block-status', 'restore']);
let mode = 'restore';
let lastCommand;

function publish(name, data) {
  const tmp = path.join(control, name + '.tmp');
  fs.writeFileSync(tmp, JSON.stringify(data) + '\n');
  fs.renameSync(tmp, path.join(control, name + '.json'));
}

function command() {
  const file = path.join(control, 'command.json');
  let stat;
  try {
    stat = fs.statSync(file);
  } catch (err) {
    if (err.code === 'ENOENT') return;
    throw err;
  }
  if (stat.ino === lastCommand) return;
  lastCommand = stat.ino;
  const { action } = JSON.parse(fs.readFileSync(file, 'utf8'));
  assert.ok(commands.has(action), '未知的专项控制指令');
  mode = action;
  publish('response', { action, ok: true });
}

const server = http.createServer((req, res) => {
  const target = new URL(req.url, 'http://127.0.0.1:3500');
  const start = req.method === 'POST' && /^\/v1\.0\/workflows\/dapr\/[^/]+-backlog-run-v1\/start$/.test(target.pathname);
  const status = req.method === 'GET' && /^\/v1\.0\/workflows\/dapr\/backlog_(?:run|retry)_[0-9a-f]{32}(?:_runtime_\d+)?$/.test(target.pathname);
  if ((mode === 'block-start' && start) || (mode === 'block-status' && status)) {
    req.resume();
    res.writeHead(503, { 'Content-Type': 'application/json' });
    res.end(JSON.stringify({ errorCode: 'ERR_RESUME_VALIDATION_UNAVAILABLE' }));
    return;
  }
  const upstream = http.request({
    host: '127.0.0.1', port: 3500, method: req.method, path: target.pathname + target.search,
    headers: req.headers,
  }, response => {
    res.writeHead(response.statusCode, response.headers);
    response.pipe(res);
  });
  upstream.on('error', () => {
    if (!res.headersSent) res.writeHead(503);
    res.end();
  });
  req.once('aborted', () => upstream.destroy());
  req.pipe(upstream);
});
server.listen(3501, '127.0.0.1', () => {
  publish('target', { base: 'http://' + appAddress });
  setInterval(command, 50);
});
