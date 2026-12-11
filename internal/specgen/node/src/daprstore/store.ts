import { randomBytes } from 'node:crypto';
import type { Fields, RecordData, Repository } from '../domain/service.js';

const DEFAULT_STORE_NAME = 'statestore';
const INDEX_KEY = 'records:index';
const RECORD_KEY_PREFIX = 'record:';
const ID_PATTERN = /^[a-f0-9]{32}$/;

export interface DaprStoreConfig {
  endpoint: string;
  storeName?: string;
}

interface StateItem {
  key: string;
  value: unknown;
}

/** 判断运行环境是否启用了 Dapr Sidecar（配置了 DAPR_HTTP_ENDPOINT 或 DAPR_HTTP_PORT）。 */
export function isDaprEnabled(env: Record<string, string | undefined> = process.env): boolean {
  return Boolean(env.DAPR_HTTP_ENDPOINT?.trim() || env.DAPR_HTTP_PORT?.trim());
}

/** 从标准 Dapr 环境变量解析 HTTP 端点与状态组件名称。 */
export function resolveDaprConfig(env: Record<string, string | undefined> = process.env): DaprStoreConfig {
  const rawEndpoint = env.DAPR_HTTP_ENDPOINT?.trim();
  const rawPort = env.DAPR_HTTP_PORT?.trim();
  const endpoint = rawEndpoint
    ? rawEndpoint.replace(/\/+$/, '')
    : rawPort
      ? `http://127.0.0.1:${rawPort}`
      : '';
  if (!endpoint) {
    throw new Error('必须配置 DAPR_HTTP_ENDPOINT 或 DAPR_HTTP_PORT');
  }
  const storeName = env.DAPR_STATE_STORE?.trim() || DEFAULT_STORE_NAME;
  return { endpoint, storeName };
}

/**
 * 通过 Node 24 内置 fetch 对接 Dapr State Store HTTP API（/v1.0/state/{store}）。
 * 零外部依赖，可在 MySQL / PostgreSQL / Redis / SQLite 等 Dapr 状态存储间无代码切换。
 */
export class DaprRepository implements Repository {
  private readonly endpoint: string;
  private readonly storeName: string;

  constructor(config: DaprStoreConfig) {
    const endpoint = config.endpoint.trim().replace(/\/+$/, '');
    if (!endpoint) {
      throw new Error('必须配置 Dapr HTTP 地址');
    }
    this.endpoint = endpoint;
    this.storeName = config.storeName?.trim() || DEFAULT_STORE_NAME;
  }

  static openFromEnv(env: Record<string, string | undefined> = process.env): DaprRepository {
    return new DaprRepository(resolveDaprConfig(env));
  }

  private stateURL(key?: string): string {
    const base = `${this.endpoint}/v1.0/state/${encodeURIComponent(this.storeName)}`;
    return key === undefined ? base : `${base}/${encodeURIComponent(key)}`;
  }

  private async saveItems(items: StateItem[]): Promise<void> {
    const response = await fetch(this.stateURL(), {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(items),
    });
    if (!response.ok) {
      const detail = (await response.text()).trim();
      throw new Error(`Dapr POST 返回 ${response.status}: ${detail}`);
    }
  }

  private async getRaw<T>(key: string): Promise<T | undefined> {
    const response = await fetch(this.stateURL(key), { method: 'GET' });
    if (response.status === 204 || response.status === 404) {
      return undefined;
    }
    const text = (await response.text()).trim();
    if (!response.ok) {
      throw new Error(`Dapr GET 返回 ${response.status}: ${text}`);
    }
    if (!text) {
      return undefined;
    }
    return JSON.parse(text) as T;
  }

  private async readIndex(): Promise<string[]> {
    const raw = await this.getRaw<unknown>(INDEX_KEY);
    if (!Array.isArray(raw)) {
      return [];
    }
    return raw.filter((item: unknown): item is string => typeof item === 'string' && ID_PATTERN.test(item));
  }

  async create(fields: Fields): Promise<RecordData> {
    const id = randomBytes(16).toString('hex');
    const record: RecordData = { id, fields: { ...fields } };
    const ids = await this.readIndex();
    if (!ids.includes(id)) {
      ids.push(id);
    }
    await this.saveItems([
      { key: RECORD_KEY_PREFIX + id, value: record },
      { key: INDEX_KEY, value: ids },
    ]);
    return record;
  }

  async find(id: string): Promise<RecordData | undefined> {
    if (!ID_PATTERN.test(id)) {
      return undefined;
    }
    const record = await this.getRaw<RecordData>(RECORD_KEY_PREFIX + id);
    if (!record || record.id !== id || !record.fields || typeof record.fields !== 'object') {
      return undefined;
    }
    return record;
  }

  async update(id: string, fields: Fields): Promise<RecordData | undefined> {
    const existing = await this.find(id);
    if (!existing) {
      return undefined;
    }
    const record: RecordData = { id, fields: { ...fields } };
    await this.saveItems([{ key: RECORD_KEY_PREFIX + id, value: record }]);
    return record;
  }

  async delete(id: string): Promise<boolean> {
    const existing = await this.find(id);
    if (!existing) {
      return false;
    }
    const response = await fetch(this.stateURL(RECORD_KEY_PREFIX + id), { method: 'DELETE' });
    if (!response.ok && response.status !== 404) {
      const detail = (await response.text()).trim();
      throw new Error(`Dapr DELETE 返回 ${response.status}: ${detail}`);
    }
    const ids = (await this.readIndex()).filter(item => item !== id);
    await this.saveItems([{ key: INDEX_KEY, value: ids }]);
    return true;
  }

  async list(): Promise<RecordData[]> {
    const ids = await this.readIndex();
    const records: RecordData[] = [];
    for (const id of ids) {
      const record = await this.find(id);
      if (record) {
        records.push(record);
      }
    }
    return records;
  }
}
