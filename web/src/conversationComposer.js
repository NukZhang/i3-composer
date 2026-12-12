// conversationComposer.js —— 对话输入框的附件、模型与语音输入纯逻辑（Gitee #IL2D3O/#IL2D3K/#IL2D3L）。
//
// 这里只放可单测的判定与状态：真实 DOM 事件、SpeechRecognition 实例与上传都留在组件里，
// 测试用同一份常量核对「超限文案、可接受类型、模型持久化键、语音错误原因」。
// 与后端 internal/bff/session_attachments.go 的上限保持一致，改一处必须改另一处。

export const ATTACHMENT_LIMITS = {
  perFile: 512 * 1024, // 单份 512 KiB
  total: 2 * 1024 * 1024, // 单条消息合计 2 MiB
  count: 8, // 单条消息最多 8 份
};

export const ATTACHMENT_ACCEPT = '.md,.markdown,.txt,.json,text/markdown,text/plain,application/json';

// KIND_BY_MIME 是后端 sessionAttachmentKind 同口径的三档映射：扩展名与 mime 都要对得上。
const KIND_BY_MIME = {
  'text/markdown': { kind: 'markdown', exts: ['.md', '.markdown'] },
  'text/plain': { kind: 'text', exts: ['.txt'] },
  'application/json': { kind: 'json', exts: ['.json'] },
};

const EXT_MIME = {
  '.md': 'text/markdown',
  '.markdown': 'text/markdown',
  '.txt': 'text/plain',
  '.json': 'application/json',
};

export function humanBytes(n) {
  if (!Number.isFinite(n) || n < 0) return '';
  if (n < 1024) return `${n} B`;
  if (n < 1024 * 1024) return `${(n / 1024).toFixed(1)} KiB`;
  return `${(n / (1024 * 1024)).toFixed(1)} MiB`;
}

export function extOf(name) {
  const base = String(name || '').split(/[\\/]/).pop() || '';
  const dot = base.lastIndexOf('.');
  return dot <= 0 ? '' : base.slice(dot).toLowerCase();
}

export function baseNameOf(name) {
  return String(name || '').split(/[\\/]/).pop() || '';
}

// mimeFor 以扩展名为主、浏览器给的 type 为辅：浏览器对 .md 往往给 text/markdown 或空串。
export function mimeFor(name, type) {
  const ext = extOf(name);
  if (EXT_MIME[ext]) return EXT_MIME[ext];
  return String(type || '');
}

// attachmentKind 返回 markdown/text/json；不接受的类型返回空串（调用方据此给出逐条原因）。
export function attachmentKind(name, mime) {
  const ext = extOf(name);
  const entry = KIND_BY_MIME[mime];
  if (!entry) return '';
  return entry.exts.includes(ext) ? entry.kind : '';
}

// classifyAttachment 把一份候选附件判成「可加 / 拒绝原因」。
// existing 是已加入的列表，用于逐条给出「合计超限 / 数量超限」，和输入框 chip 位置一致。
export function classifyAttachment(candidate, existing = []) {
  const name = baseNameOf(candidate?.name);
  const size = Number(candidate?.size || 0);
  if (!name) return { ok: false, reason: '缺少文件名' };
  const mime = mimeFor(name, candidate?.mime || candidate?.type);
  const kind = attachmentKind(name, mime);
  if (!kind) return { ok: false, reason: `只接受 .md / .txt / .json 纯文本（${name}）` };
  if (size > ATTACHMENT_LIMITS.perFile) {
    return { ok: false, reason: `${name} 超过单份 512 KiB（${humanBytes(size)}）` };
  }
  if (existing.length >= ATTACHMENT_LIMITS.count) {
    return { ok: false, reason: `单条消息最多 ${ATTACHMENT_LIMITS.count} 份附件` };
  }
  const total = existing.reduce((sum, item) => sum + Number(item.size || 0), 0) + size;
  if (total > ATTACHMENT_LIMITS.total) {
    return { ok: false, reason: `附件合计超过 2 MiB（加上 ${name} 后 ${humanBytes(total)}）` };
  }
  // 正文随 chip 一起保存：发送时直接取，避免再读一次文件；它只进私有转录目录，不进账本。
  return { ok: true, attachment: { name, mime, kind, size, text: String(candidate?.text ?? '') } };
}

// addAttachment 把候选并进列表：返回新列表与逐条拒绝原因，不修改入参。
export function addAttachment(list, candidate) {
  const verdict = classifyAttachment(candidate, list);
  if (!verdict.ok) return { list, error: verdict.reason };
  if (list.some((item) => item.name === verdict.attachment.name)) {
    return { list, error: `已添加过 ${verdict.attachment.name}` };
  }
  return { list: [...list, verdict.attachment], error: '' };
}

export function removeAttachment(list, name) {
  return list.filter((item) => item.name !== name);
}

// attachmentPayload 是提交给 sendSessionMessage 的形状：只带 name / mime / text。
export function attachmentPayload(list) {
  return list.map((item) => ({ name: item.name, mime: item.mime, text: item.text ?? '' }));
}

// 模型选择持久化：key 带会话 ID，切会话各自恢复；未选定或不在白名单时回默认模型。
export function modelStorageKey(sessionId) {
  return `i3.session.model.${sessionId || 'default'}`;
}

export function resolveModel(stored, catalog) {
  const models = Array.isArray(catalog?.models) ? catalog.models : [];
  const fallback = catalog?.default || '';
  if (stored && models.includes(stored)) return stored;
  return fallback;
}

export function rememberModel(storage, sessionId, model) {
  if (!storage || !sessionId) return;
  try {
    if (model) storage.setItem(modelStorageKey(sessionId), model);
    else storage.removeItem(modelStorageKey(sessionId));
  } catch {
    // 隐私模式或配额满时忽略：选择只影响本轮请求，不写进账本。
  }
}

export function recallModel(storage, sessionId) {
  if (!storage || !sessionId) return '';
  try {
    return storage.getItem(modelStorageKey(sessionId)) || '';
  } catch {
    return '';
  }
}

// 语音输入（Gitee #IL2D3L）：只看浏览器有没有构造器，不请求后端。
export function speechRecognitionCtor(scope = globalThis) {
  return scope?.SpeechRecognition || scope?.webkitSpeechRecognition || null;
}

// SPEECH_ERRORS 是给用户看的中文原因：不弹原始错误码。
export const SPEECH_ERRORS = {
  'not-allowed': '浏览器拒绝了麦克风权限，请在地址栏的站点设置里允许后重试。',
  'service-not-allowed': '浏览器拒绝了麦克风权限，请在地址栏的站点设置里允许后重试。',
  'audio-capture': '没有找到可用的麦克风，请检查设备后重试。',
  network: '语音识别服务不可用，请检查网络后重试。',
  'no-speech': '没有听到语音，请靠近麦克风再说一次。',
  aborted: '语音输入已停止。',
  'language-not-supported': '当前浏览器不支持中文语音识别。',
};

export function speechErrorText(code) {
  return SPEECH_ERRORS[code] || '语音识别失败，请重试或改用键盘输入。';
}

// mergeSpeechFinal 把一句 final 结果追加到草稿末尾：保留原有文字，中间补一个空格或换行。
export function mergeSpeechFinal(draft, phrase) {
  const add = String(phrase || '').trim();
  if (!add) return draft;
  const base = String(draft || '');
  if (!base) return add;
  if (/\s$/.test(base)) return base + add;
  // 中文之间不留空格，中文与英文/数字之间补一个空格。
  const needsSpace = /[a-zA-Z0-9]$/.test(base) && /^[a-zA-Z0-9]/.test(add);
  return base + (needsSpace ? ' ' : '') + add;
}

// readFiles 把 FileList/DataTransferItemList 读成 {name, mime, size, text}：
// 只在读取成功后交给 text，非文本文件读出来也进不了附件（类型判定在前）。
export async function readFileAttachment(file) {
  const text = typeof file.text === 'function' ? await file.text() : '';
  return { name: baseNameOf(file.name), mime: mimeFor(file.name, file.type), size: Number(file.size || 0), text };
}
