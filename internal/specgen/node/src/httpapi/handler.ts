import type { IncomingMessage, RequestListener, ServerResponse } from 'node:http';
import { InvalidRecord, type Fields, type Service } from '../domain/service.js';

function json(response: ServerResponse, status: number, value: unknown): void {
  response.writeHead(status, { 'Content-Type': 'application/json; charset=utf-8' });
  response.end(JSON.stringify(value));
}

async function decode(request: IncomingMessage): Promise<Fields> {
  const chunks: Buffer[] = [];
  let length = 0;
  for await (const chunk of request) {
    length += chunk.length;
    if (length > 1_048_576) throw new InvalidRecord('请求体超过 1 MiB');
    chunks.push(chunk);
  }
  let value: unknown;
  try {
    value = JSON.parse(Buffer.concat(chunks).toString('utf8'));
  } catch {
    throw new InvalidRecord('请求体必须是一个字段对象');
  }
  if (!value || typeof value !== 'object' || Array.isArray(value) ||
      Object.values(value).some(field => typeof field !== 'string')) {
    throw new InvalidRecord('请求体必须是字符串字段对象');
  }
  return value as Fields;
}

async function route(service: Service, req: IncomingMessage, res: ServerResponse): Promise<void> {
  if (req.method === 'GET' && req.url === '/healthz') {
    json(res, 200, { ok: true, unit: process.env.I3_UNIT_ID, commit: process.env.COMMIT });
    return;
  }
  if (req.method === 'POST' && req.url === '/records') {
    json(res, 201, await service.register(await decode(req)));
    return;
  }
  const match = req.method === 'GET' && /^\/records\/([a-f0-9]{32})$/.exec(req.url ?? '');
  if (match) {
    const record = await service.find(match[1]);
    if (record) {
      json(res, 200, record);
      return;
    }
  }
  json(res, 404, { error: '找不到记录' });
}

export function handler(service: Service): RequestListener {
  return (req, res) => {
    void route(service, req, res).catch((error: unknown) => {
      if (error instanceof InvalidRecord) {
        json(res, 400, { error: error.message });
      } else {
        console.error(error);
        json(res, 500, { error: '无法访问记录' });
      }
    });
  };
}
