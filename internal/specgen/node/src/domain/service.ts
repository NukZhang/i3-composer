import { entity, rules } from './schema.js';

export type Fields = Record<string, string>;
export type RecordData = { id: string; fields: Fields };

export interface Repository {
  create(fields: Fields): Promise<RecordData>;
  find(id: string): Promise<RecordData | undefined>;
}

export class InvalidRecord extends Error {}

export class Service {
  private readonly repository: Repository;

  constructor(repository: Repository) {
    this.repository = repository;
  }

  register(fields: Fields): Promise<RecordData> {
    for (const rule of rules) {
      const present = Object.hasOwn(fields, rule.name);
      const value = fields[rule.name];
      if (rule.required && (!present || value.trim() === '')) {
        throw new InvalidRecord(entity + '字段' + rule.name + '为必填项');
      }
      if (present && rule.kind === 'enum' && !rule.values?.includes(value)) {
        throw new InvalidRecord(entity + '字段' + rule.name + '的值不在允许范围');
      }
    }
    for (const key of Object.keys(fields)) {
      if (!rules.some(rule => rule.name === key)) {
        throw new InvalidRecord('未声明字段 ' + key);
      }
    }
    return this.repository.create(fields);
  }

  find(id: string): Promise<RecordData | undefined> {
    return this.repository.find(id);
  }
}
