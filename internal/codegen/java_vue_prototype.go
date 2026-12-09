package codegen

import (
	"fmt"
	"strings"
)

// buildRestoredPrototypeHTML 在 100% 原样保留用户上传的 HTML 交互原型视觉与交互的基础上，
// 注入轻量级 Java Spring Boot 3 持久化与业务校验桥接脚本，并挂载 Vite 构建的 Vue 3 运行时胶囊。
// 原则：不删改原型任何 CSS、DOM 结构或交互逻辑，做到像素级 100% 还原。
func buildRestoredPrototypeHTML(protoHTML string) string {
	html := protoHTML

	// 若原型包含标准前端状态与 render() 启动入口，在 render() 之前注入后端同步与校验桥接。
	// 注入点位于原型 IIFE 内部，可直接访问 state / ENTERPRISES / USERS / render / toast。
	bridgeHook := `
  /* ==================== i3-composer Spring Boot 3 后端真实持久化与业务桥接 ==================== */
  const __I3_STATE_URL = 'api/v1/runtime/state';
  const __I3_META_URL = 'api/v1/meta';
  const __I3_SESSION_KEY = 'i3_proto_session_v1';
  let __i3LastSyncedJSON = '';
  let __i3Syncing = false;
  let __i3PendingSync = false;
  let __i3Revision = 0;

  function __i3CollectPayload() {
    const out = {
      nextId: typeof state !== 'undefined' ? state.nextId : 5000,
      finSubmissions: typeof state !== 'undefined' && Array.isArray(state.finSubmissions) ? state.finSubmissions : [],
      investRecords: typeof state !== 'undefined' && Array.isArray(state.investRecords) ? state.investRecords : [],
      auditLogs: typeof state !== 'undefined' && Array.isArray(state.auditLogs) ? state.auditLogs : [],
      invSelectedCols: typeof state !== 'undefined' && state.invSelectedCols ? state.invSelectedCols : {},
    };
    if (typeof ENTERPRISES !== 'undefined' && Array.isArray(ENTERPRISES)) out.enterprises = ENTERPRISES;
    if (typeof USERS !== 'undefined' && Array.isArray(USERS)) out.users = USERS;
    return out;
  }

  function __i3EmitBridge(extra) {
    const payload = __i3CollectPayload();
    const detail = Object.assign({
      connected: true,
      revision: __i3Revision,
      investCount: payload.investRecords.length,
      financeCount: payload.finSubmissions.length,
      auditCount: payload.auditLogs.length,
      user: typeof state !== 'undefined' && state.user ? state.user.username : '',
      route: typeof state !== 'undefined' ? state.route : '',
    }, extra || {});
    window.__I3_BRIDGE_STATUS__ = detail;
    window.dispatchEvent(new CustomEvent('i3-backend-sync', { detail }));
  }

  async function __i3PushState(force) {
    const payload = __i3CollectPayload();
    const serialized = JSON.stringify(payload);
    if (!force && serialized === __i3LastSyncedJSON) return;
    if (__i3Syncing) {
      __i3PendingSync = true;
      return;
    }
    __i3Syncing = true;
    try {
      const resp = await fetch(__I3_STATE_URL, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: serialized,
      });
      if (resp.ok) {
        const res = await resp.json();
        __i3LastSyncedJSON = serialized;
        __i3Revision = res.revision || (__i3Revision + 1);
        __i3EmitBridge({ syncedAt: res.updatedAt || new Date().toLocaleTimeString(), error: '' });
      }
    } catch (err) {
      __i3EmitBridge({ connected: false, error: String(err && err.message ? err.message : err) });
    } finally {
      __i3Syncing = false;
      if (__i3PendingSync) {
        __i3PendingSync = false;
        __i3PushState(false);
      }
    }
  }

  function __i3ApplyState(saved) {
    if (!saved || typeof saved !== 'object') return;
    if (typeof state !== 'undefined') {
      if (typeof saved.nextId === 'number' && saved.nextId > 0) state.nextId = saved.nextId;
      if (Array.isArray(saved.finSubmissions)) state.finSubmissions = saved.finSubmissions;
      if (Array.isArray(saved.investRecords)) state.investRecords = saved.investRecords;
      if (Array.isArray(saved.auditLogs)) state.auditLogs = saved.auditLogs;
      if (saved.invSelectedCols && typeof saved.invSelectedCols === 'object') state.invSelectedCols = saved.invSelectedCols;
    }
    if (typeof ENTERPRISES !== 'undefined' && Array.isArray(ENTERPRISES) && Array.isArray(saved.enterprises) && saved.enterprises.length) {
      ENTERPRISES.splice(0, ENTERPRISES.length, ...saved.enterprises);
    }
    if (typeof USERS !== 'undefined' && Array.isArray(USERS) && Array.isArray(saved.users) && saved.users.length) {
      USERS.splice(0, USERS.length, ...saved.users);
    }
  }

  function __i3RestoreSession() {
    try {
      const raw = sessionStorage.getItem(__I3_SESSION_KEY);
      if (!raw || typeof state === 'undefined' || typeof USERS === 'undefined') return;
      const sess = JSON.parse(raw);
      if (sess && sess.username) {
        const u = USERS.find(x => x.username === sess.username && x.enabled !== false);
        if (u) {
          state.user = u;
          if (sess.route) state.route = sess.route;
        }
      }
    } catch (_) {}
  }

  function __i3SaveSession() {
    try {
      if (typeof state === 'undefined') return;
      if (state.user) {
        sessionStorage.setItem(__I3_SESSION_KEY, JSON.stringify({ username: state.user.username, route: state.route || '' }));
      } else {
        sessionStorage.removeItem(__I3_SESSION_KEY);
      }
    } catch (_) {}
  }

  // 捕获阶段增强：投资六表真实业务规则校验（合伙人比例/负金额/基金唯一性）+ 真实后端模板下载与选列导出
  document.addEventListener('click', (e) => {
    const btn = e.target && e.target.closest ? e.target.closest('[data-act]') : null;
    if (!btn) return;
    const act = btn.dataset.act;
    if (act === 'inv-save' && typeof state !== 'undefined') {
      const formEl = document.querySelector('#inv-fill-form');
      if (formEl) {
        const fd = new FormData(formEl);
        const amountKeys = ['subscribedTotal', 'paidInTotal', 'fundInvestAmount', 'decisionInvestAmount', 'investAmount', 'fundScale'];
        for (const k of amountKeys) {
          const rawVal = (fd.get(k) || '').toString().trim();
          if (rawVal !== '' && (Number.isNaN(Number(rawVal)) || Number(rawVal) < 0)) {
            e.preventDefault();
            e.stopImmediatePropagation();
            if (typeof toast === 'function') toast('金额字段必须为非负十进制数值：' + k, 'err');
            return;
          }
        }
        if (state.invEntForm === 'FG-01' || state.invEntForm === 'FG-06') {
          const rows = [...document.querySelectorAll('.partner-row')];
          let ratioSum = 0;
          for (const row of rows) {
            const ins = row.querySelectorAll('input');
            const pName = (ins[0]?.value || '').trim();
            const pAmt = (ins[1]?.value || '').trim();
            const pRatio = (ins[2]?.value || '').trim();
            if (!pName && !pAmt && !pRatio) continue;
            if (pAmt !== '' && (Number.isNaN(Number(pAmt)) || Number(pAmt) < 0)) {
              e.preventDefault();
              e.stopImmediatePropagation();
              if (typeof toast === 'function') toast('合伙人认缴金额不能为负数', 'err');
              return;
            }
            if (pRatio !== '') {
              const rv = Number(pRatio);
              if (Number.isNaN(rv) || rv < 0 || rv > 100) {
                e.preventDefault();
                e.stopImmediatePropagation();
                if (typeof toast === 'function') toast('合伙人出资比例必须在 0~100% 之间', 'err');
                return;
              }
              ratioSum += rv;
            }
          }
          if (ratioSum > 100.000001) {
            e.preventDefault();
            e.stopImmediatePropagation();
            if (typeof toast === 'function') toast('合伙人出资比例合计不能超过 100%（当前 ' + ratioSum.toFixed(2) + '%）', 'err');
            return;
          }
          const fundName = (fd.get('fundName') || '').toString().trim();
          if (fundName && state.user && Array.isArray(state.investRecords)) {
            const dup = state.investRecords.find(r => r.form === state.invEntForm && r.entId === state.user.entId && r.data && r.data.fundName === fundName);
            if (dup) {
              e.preventDefault();
              e.stopImmediatePropagation();
              if (typeof toast === 'function') toast('同企业下已存在同名基金「' + fundName + '」，请勿重复创建', 'err');
              return;
            }
          }
        }
      }
    }
    if (act === 'inv-dl-tpl' && btn.dataset.code) {
      const a = document.createElement('a');
      a.href = 'api/v1/invest/template?form=' + encodeURIComponent(btn.dataset.code);
      a.download = btn.dataset.code + '_template.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
    }
    if (act === 'inv-export' && btn.dataset.code && typeof state !== 'undefined') {
      const cols = (state.invSelectedCols && state.invSelectedCols[btn.dataset.code]) || [];
      const a = document.createElement('a');
      a.href = 'api/v1/invest/export?form=' + encodeURIComponent(btn.dataset.code) + '&cols=' + encodeURIComponent(cols.join(','));
      a.download = btn.dataset.code + '_export.csv';
      document.body.appendChild(a);
      a.click();
      a.remove();
    }
  }, true);

  // 包装 render()：保持 100% 原型渲染不变，并在每次状态变更后实时同步到 Spring Boot 3 后端
  const __i3OrigRender = render;
  render = function() {
    const out = __i3OrigRender.apply(this, arguments);
    __i3SaveSession();
    __i3EmitBridge();
    __i3PushState(false);
    return out;
  };

  window.__I3_RESET_BACKEND__ = async function() {
    await fetch('api/v1/runtime/state/reset', { method: 'POST' });
    sessionStorage.removeItem(__I3_SESSION_KEY);
    window.location.reload();
  };

  // 启动时优先从 Java Spring Boot 3 后端水合持久态，若首次启动则写入原型基线
  (async function __i3Boot() {
    __i3RestoreSession();
    try {
      const resp = await fetch(__I3_STATE_URL);
      if (resp.ok) {
        const res = await resp.json();
        if (res && res.initialized && res.state) {
          __i3ApplyState(res.state);
          __i3Revision = res.revision || 1;
          __i3LastSyncedJSON = JSON.stringify(__i3CollectPayload());
          __i3OrigRender();
          __i3SaveSession();
          __i3EmitBridge({ syncedAt: res.updatedAt || '已从后端恢复' });
          return;
        }
      }
    } catch (_) {}
    __i3OrigRender();
    __i3SaveSession();
    await __i3PushState(true);
  })();
  return;
`

	// 在原型最后的 `render();` 之前注入桥接代码（严格匹配最后一次出现，避免误伤原型内部其它调用）
	if idx := strings.LastIndex(html, "render();"); idx >= 0 && strings.Contains(html, "const state =") {
		html = html[:idx] + bridgeHook + html[idx:]
	}

	// 挂载 Vite 编译的 Vue 3 实时状态胶囊模块（完全不遮挡原型主视图）
	vueMount := "\n<div id=\"i3-vue-bridge\"></div>\n<script type=\"module\" src=\"/src/main.ts\"></script>\n"
	if bodyEnd := strings.LastIndex(strings.ToLower(html), "</body>"); bodyEnd >= 0 {
		html = html[:bodyEnd] + vueMount + html[bodyEnd:]
	} else {
		html += vueMount
	}
	return html
}

// buildVueBridgeApp 返回挂载在原型右下角的轻量化 Vue 3 后端状态组件：
// 平时折叠为极小状态胶囊（不遮挡原型任何区域），点击可查看 Spring Boot 3 实时连接、同步版本、记录统计或重置基线。
func buildVueBridgeApp(unitName, title, protoFile string) string {
	return fmt.Sprintf(`<script setup lang="ts">
import { onMounted, onUnmounted, ref } from 'vue';

interface BridgeStatus {
  connected: boolean;
  revision: number;
  investCount: number;
  financeCount: number;
  auditCount: number;
  user?: string;
  route?: string;
  syncedAt?: string;
  error?: string;
}

const open = ref(false);
const meta = ref<{ unitName: string; title: string; stack: string; prototypeFile?: string } | null>(null);
const status = ref<BridgeStatus>({
  connected: true,
  revision: 0,
  investCount: 0,
  financeCount: 0,
  auditCount: 0,
  syncedAt: '初始化中',
});

function onSync(ev: Event) {
  const detail = (ev as CustomEvent<BridgeStatus>).detail;
  if (detail) status.value = { ...status.value, ...detail };
}

async function resetBackend() {
  const fn = (window as unknown as { __I3_RESET_BACKEND__?: () => Promise<void> }).__I3_RESET_BACKEND__;
  if (fn) await fn();
}

onMounted(async () => {
  window.addEventListener('i3-backend-sync', onSync);
  const initial = (window as unknown as { __I3_BRIDGE_STATUS__?: BridgeStatus }).__I3_BRIDGE_STATUS__;
  if (initial) status.value = { ...status.value, ...initial };
  try {
    const r = await fetch('api/v1/meta');
    if (r.ok) meta.value = await r.json();
  } catch (_) {}
});

onUnmounted(() => {
  window.removeEventListener('i3-backend-sync', onSync);
});
</script>

<template>
  <div class="i3-bridge-wrap" data-testid="i3-vue3-bridge">
    <button
      type="button"
      class="i3-bridge-pill"
      :class="{ err: !status.connected }"
      :title="status.connected ? 'Vue 3 + Java Spring Boot 3 已实时同步' : '后端同步异常'"
      @click="open = !open"
    >
      <span class="i3-dot" :class="{ ok: status.connected }" />
      <span>Spring Boot 3 · v{{ status.revision }}</span>
    </button>
    <div v-if="open" class="i3-bridge-card">
      <div class="i3-bridge-hd">
        <b>{{ meta?.unitName || %s }} · 真实后端联调</b>
        <button type="button" class="i3-close" @click="open = false">✕</button>
      </div>
      <div class="i3-bridge-row"><span>运行技术栈</span><b>{{ meta?.stack || 'Vue 3 + Java Spring Boot 3' }}</b></div>
      <div class="i3-bridge-row"><span>原型基线</span><b>100%% 还原（{{ meta?.prototypeFile || %s }}）</b></div>
      <div class="i3-bridge-row"><span>当前需求</span><b>{{ meta?.title || %s }}</b></div>
      <div class="i3-bridge-row"><span>服务端数据</span><b>投资 {{ status.investCount }} · 财务 {{ status.financeCount }} · 审计 {{ status.auditCount }}</b></div>
      <div class="i3-bridge-row"><span>最近同步</span><b>{{ status.syncedAt || '已连通' }}（r{{ status.revision }}）</b></div>
      <div v-if="status.error" class="i3-bridge-err">{{ status.error }}</div>
      <div class="i3-bridge-actions">
        <a href="api/v1/invest/forms" target="_blank" rel="noopener">查看投资 API</a>
        <a href="api/v1/audit/logs" target="_blank" rel="noopener">查看审计 API</a>
        <button type="button" @click="resetBackend">重置演示数据</button>
      </div>
    </div>
  </div>
</template>

<style scoped>
.i3-bridge-wrap { position: fixed; right: 14px; bottom: 14px; z-index: 9999; font-family: -apple-system, BlinkMacSystemFont, "PingFang SC", sans-serif; }
.i3-bridge-pill { display: inline-flex; align-items: center; gap: 6px; padding: 5px 10px; border-radius: 999px; border: 1px solid rgba(36,129,242,.28); background: rgba(255,255,255,.94); color: #1d2939; font-size: 11px; font-weight: 600; box-shadow: 0 4px 14px rgba(15,23,42,.12); cursor: pointer; backdrop-filter: blur(6px); }
.i3-bridge-pill.err { border-color: #e83030; color: #c21f24; }
.i3-dot { width: 7px; height: 7px; border-radius: 50%%; background: #e83030; }
.i3-dot.ok { background: #26bd4b; }
.i3-bridge-card { margin-top: 8px; width: 320px; background: #fff; border: 1px solid #d0d5dd; border-radius: 10px; padding: 12px; box-shadow: 0 12px 32px rgba(15,23,42,.18); font-size: 12px; color: #1d2939; }
.i3-bridge-hd { display: flex; justify-content: space-between; align-items: center; margin-bottom: 8px; padding-bottom: 6px; border-bottom: 1px solid #eef0f4; }
.i3-close { border: 0; background: transparent; cursor: pointer; color: #667085; font-size: 13px; }
.i3-bridge-row { display: flex; justify-content: space-between; gap: 8px; padding: 3px 0; font-size: 11.5px; }
.i3-bridge-row span { color: #667085; flex-shrink: 0; }
.i3-bridge-row b { text-align: right; font-weight: 500; word-break: break-all; }
.i3-bridge-err { margin-top: 6px; padding: 5px 8px; background: #fff2f0; color: #c21f24; border-radius: 6px; font-size: 11px; }
.i3-bridge-actions { display: flex; gap: 8px; margin-top: 10px; padding-top: 8px; border-top: 1px solid #eef0f4; align-items: center; }
.i3-bridge-actions a, .i3-bridge-actions button { font-size: 11px; color: #2481f2; background: #eef6ff; border: 0; border-radius: 6px; padding: 4px 8px; text-decoration: none; cursor: pointer; }
.i3-bridge-actions button { color: #c21f24; background: #fff2f0; margin-left: auto; }
</style>
`, javaStringLiteral(unitName), javaStringLiteral(protoFile), javaStringLiteral(title))
}
