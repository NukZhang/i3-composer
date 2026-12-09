const http = require('node:http');

http.createServer(async (req, res) => {
  try {
    if (req.method !== 'POST' || req.url !== '/v1/chat/completions') {
      res.writeHead(404).end();
      return;
    }
    const body = [];
    for await (const part of req) body.push(part);
    const { model } = JSON.parse(Buffer.concat(body));
    res.writeHead(200, { 'content-type': 'application/json' });
    res.end(JSON.stringify({ id: 'docker-fixture', model, choices: [{
      finish_reason: 'stop', message: { content: '本机 Docker 合成模型回复' },
    }] }));
  } catch {
    res.writeHead(400).end();
  }
}).listen(8081, '127.0.0.1');
