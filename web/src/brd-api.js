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
  confirm(project, version) {
    return readJSON(versionPath(project, version) + '/confirm', { method: 'POST' });
  },
  originalURL(project, version) {
    return versionPath(project, version) + '/original';
  },
};
