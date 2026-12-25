import { ApiError } from './api.js';

const brdPath = project => '/api/projects/' + encodeURIComponent(project) + '/brd';
const versionPath = (project, version) => brdPath(project) + '/versions/' + encodeURIComponent(version);

async function readJSON(path, options) {
  const response = await fetch(path, options);
  const body = await response.json().catch(() => null);
  if (!response.ok || body?.retryable) {
    throw new ApiError(body?.error || 'BRD 请求失败（HTTP ' + response.status + '）', response.status, body);
  }
  return body;
}

export const brdAPI = {
  upload(project, file) {
    const body = new FormData();
    body.append('file', file);
    return readJSON(brdPath(project) + '/uploads', { method: 'POST', body });
  },
  version(project, version, signal) {
    return readJSON(versionPath(project, version), { signal });
  },
  confirm(project, version, reason) {
    // 理由只在「评审有阻断项」时必填；不填就不带字段，老账本的确认事实形状不变。
    const text = typeof reason === 'string' ? reason.trim() : '';
    return readJSON(versionPath(project, version) + '/confirm', {
      method: 'POST',
      ...(text ? { body: JSON.stringify({ reason: text }) } : {}),
    });
  },
  originalURL(project, version) {
    return versionPath(project, version) + '/original';
  },
  // 标准 BRD 模板下载与实时解析检查（Gitee #IL5685 / #IL5X7M）。
  templateDownloadURL(projectName) {
    const q = projectName ? '?projectName=' + encodeURIComponent(projectName) : '';
    return '/api/templates/brd' + q;
  },
  templateSpec(projectName) {
    const q = projectName ? '&projectName=' + encodeURIComponent(projectName) : '';
    return readJSON('/api/brd/template?format=json' + q);
  },
  checkTemplate(text, file) {
    return readJSON('/api/brd/check', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ text: text || '', file: file || '' }),
    });
  },
};

// BRD 评审（Gitee #IL2RJ8）：发起是异步的，读回执带当前结论与后台进度；
// 读不到就说读不到，不返回一个空壳评审。
export const brdReviewAPI = {
  status(project, version, signal) {
    return readJSON(versionPath(project, version) + '/review', { signal });
  },
  start(project, version) {
    return readJSON(versionPath(project, version) + '/review', { method: 'POST' });
  },
};
