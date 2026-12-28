<script setup>
import { computed, nextTick, onBeforeUnmount, onMounted, reactive, ref, watch } from 'vue';
import PrototypeImportPreview from './PrototypeImportPreview.vue';
import { api, MAX_PROTOTYPE_IMPORT_BYTES } from '../api.js';
import { S, currentUnit, refresh, refreshUnit, toast } from '../store.js';
import { resolvePrototypeViewState, shouldShowNativeFrameMask } from '../prototypeView.js';

const props = defineProps({
  unit: { type: String, required: true },
  imports: { type: Array, required: true },
  annotations: { type: Array, required: true },
  canWrite: { type: Boolean, required: true },
  canUploadDelivery: { type: Boolean, default: false },
  preferredSeq: { type: Number, default: null },
  loading: { type: Boolean, default: false },
  loadError: { type: Boolean, default: false },
});
const emit = defineEmits(['retry']);

const history = computed(() => props.imports.slice().sort((a, b) => b.seq - a.seq));
const requestedSeq = ref(null);
const lastSeq = ref(null);
const selected = computed(() => history.value.find((item) => item.seq === requestedSeq.value)
  || history.value.find((item) => item.seq === lastSeq.value)
  || history.value.find((item) => item.seq === props.preferredSeq) || history.value[0]);
const ANNOTATION_CHANNEL = 'i3-prototype-annotations';
const NATIVE_VIEWPORT_PRESETS = [
  { id: 'desktop-1280', label: '桌面 1280px', width: 1280, fit: false },
  { id: 'fit-1280', label: '缩放适配 1280px', width: 1280, fit: true },
  { id: 'desktop-1440', label: '宽屏 1440px', width: 1440, fit: false },
  { id: 'auto', label: '跟随容器', width: 0, fit: false },
];
const anchorPath = /^(?:[0-9]{1,6}(?:\/[0-9]{1,6})*)?$/;
const routeEncoder = new TextEncoder();
const fileInput = ref(null);
const deliveryInput = ref(null);
const overlay = ref(null);
const note = ref(null);
const nativeFrame = ref(null);
const nativeViewport = ref(null);
const nativeViewportPreset = ref('desktop-1280');
const nativeViewportSize = reactive({ width: 0, height: 0 });
const nativeFullscreen = ref(false);
const nativeRoute = ref(null);
const previewReady = ref(false);
const interactive = computed(() => selected.value?.mediaType === 'text/html');
const viewState = computed(() => resolvePrototypeViewState({
  loading: props.loading,
  loadError: props.loadError,
  selected: selected.value,
}));
const nativeFrameLoadedSeq = ref(null);
const showNativeFrameMask = computed(() => shouldShowNativeFrameMask({
  interactive: interactive.value,
  selectedSeq: selected.value?.seq ?? null,
  loadedSeq: nativeFrameLoadedSeq.value,
}));
let nativeFrameFallbackTimer = null;
function clearNativeFrameTimer() {
  if (nativeFrameFallbackTimer) {
    clearTimeout(nativeFrameFallbackTimer);
    nativeFrameFallbackTimer = null;
  }
}
function markNativeFrameReady(seq) {
  if (seq == null || selected.value?.seq !== seq) return;
  clearNativeFrameTimer();
  nativeFrameLoadedSeq.value = seq;
}
function onNativeFrameLoad(seq) {
  markNativeFrameReady(seq);
}
// 工作台三栏中间区域较窄，默认以 1280px 桌面视口 1:1 渲染（可横向滚动或一键全屏），
// 避免桌面原型误触发窄屏/移动端断点；也可切到“缩放适配”整屏查看。
const nativePreset = computed(() =>
  NATIVE_VIEWPORT_PRESETS.find((preset) => preset.id === nativeViewportPreset.value) || NATIVE_VIEWPORT_PRESETS[0]);
const nativeTargetWidth = computed(() => nativePreset.value.width);
const nativeScale = computed(() => {
  const { width: target, fit } = nativePreset.value;
  const actual = nativeViewportSize.width;
  if (!fit || !target || !actual || actual >= target) return 1;
  return actual / target;
});
const nativeScaleLabel = computed(() => {
  if (!nativeViewportSize.width) return '';
  const target = nativeTargetWidth.value;
  const width = Math.round(target && target > nativeViewportSize.width ? target : nativeViewportSize.width);
  return width + 'px · ' + Math.round(nativeScale.value * 100) + '%';
});
const nativeFrameStyle = computed(() => {
  const target = nativeTargetWidth.value;
  const scale = nativeScale.value;
  if (scale < 1 && nativeViewportSize.height) {
    return {
      width: target + 'px',
      height: (nativeViewportSize.height / scale) + 'px',
      transform: 'scale(' + scale + ')',
    };
  }
  if (target) {
    return { minWidth: target + 'px' };
  }
  return undefined;
});
const openEvidence = ref(null);
const locationStatus = ref('');
const readyToDraw = computed(() => interactive.value ? nativeRoute.value !== null : previewReady.value);
const uploading = ref(false);
const saving = ref(false);
const uploadError = ref('');
const lastUploadAssetWarning = ref('');
const lastUploadMissingAssets = ref([]);
const activeRelativeAssetsWarning = computed(() => {
  const sel = selected.value;
  if (sel && sel.relativeAssetsWarning) return sel.relativeAssetsWarning;
  if (sel && Array.isArray(sel.missingAssets) && sel.missingAssets.length) {
    return `检测到当前 HTML 引用了未一并上传的本地相对资源（如 ${sel.missingAssets.slice(0, 3).join('、')}），沙箱预览不会加载外部相对文件；建议上传单文件内联 HTML、含资源的 .zip 包，或经 WorkBuddy 自动内联推送。`;
  }
  return lastUploadAssetWarning.value || '';
});
const activeMissingAssets = computed(() => {
  const sel = selected.value;
  if (sel && Array.isArray(sel.missingAssets) && sel.missingAssets.length) return sel.missingAssets;
  return lastUploadMissingAssets.value || [];
});

const drawing = ref(false);
const snapshotReview = reactive({ box: null, text: '', error: '' });
const nativeReview = reactive({ box: null, text: '', error: '' });
const review = computed(() => interactive.value ? nativeReview : snapshotReview);
const canLocate = computed(() => nativeRoute.value !== null && !drawing.value && !nativeReview.box && !saving.value);
const importAnnotations = computed(() => {
  if (!selected.value) return [];
  return props.annotations.filter((annotation) => annotation.importSeq === selected.value.seq);
});
const visibleAnnotations = computed(() => importAnnotations.value.filter((annotation) =>
  interactive.value ? annotation.preview?.route === nativeRoute.value : !annotation.preview));
const lines = computed(() => visibleAnnotations.value.filter((annotation) => annotation.line));
const boxes = computed(() => visibleAnnotations.value.filter((annotation) => !annotation.line && validBox(annotation)));
const cursor = ref(null);
let drawButton = null;
let start = null;
let pointerId = null;
let selectionRevision = 0;
let manualSelectionRevision = 0;
let pickerTarget = null;
let locationSequence = 0;
let locationRequest = null;
let locationTimeout;
const lifetime = new AbortController();
onMounted(() => {
  window.addEventListener('message', receiveNativeMessage);
  window.addEventListener('keydown', handleGlobalKeydown);
});
onBeforeUnmount(() => {
  window.removeEventListener('message', receiveNativeMessage);
  window.removeEventListener('keydown', handleGlobalKeydown);
  lifetime.abort();
  clearLocation();
  clearNativeFrameTimer();
});

function handleGlobalKeydown(event) {
  if (event.key !== 'Escape' || !nativeFullscreen.value || drawing.value || nativeReview.box) return;
  event.preventDefault();
  nativeFullscreen.value = false;
}

watch(nativeViewport, (el, _, onCleanup) => {
  if (!el) {
    nativeViewportSize.width = 0;
    nativeViewportSize.height = 0;
    return;
  }
  const update = () => {
    nativeViewportSize.width = el.clientWidth;
    nativeViewportSize.height = el.clientHeight;
  };
  update();
  if (typeof ResizeObserver === 'undefined') return;
  const observer = new ResizeObserver(update);
  observer.observe(el);
  onCleanup(() => observer.disconnect());
}, { flush: 'post' });

watch(interactive, (ok) => {
  if (!ok) nativeFullscreen.value = false;
});

function stopDrawing() {
  const pointer = pointerId;
  pointerId = null;
  if (pointer !== null && overlay.value?.hasPointerCapture(pointer)) overlay.value.releasePointerCapture(pointer);
  drawing.value = false;
  cursor.value = null;
  start = null;
}

function clearReview(target) {
  target.box = null;
  target.text = '';
  target.error = '';
}

function resetDrawing() {
  stopDrawing();
  clearReview(review.value);
}

watch(() => selected.value?.seq, (seq) => {
  lastSeq.value = seq ?? null;
  selectionRevision++;
  previewReady.value = false;
  stopDrawing();
  clearReview(snapshotReview);
  clearReview(nativeReview);
  nativeRoute.value = null;
  openEvidence.value = null;
  clearLocation();
  clearNativeFrameTimer();
  nativeFrameLoadedSeq.value = null;
  if (seq != null && interactive.value) {
    // 兜底定时释放遮罩，避免慢网络或异常脚本导致加载遮罩永悬。
    nativeFrameFallbackTimer = setTimeout(() => {
      markNativeFrameReady(seq);
    }, 8000);
  }
}, { immediate: true, flush: 'sync' });
watch(() => props.canWrite, (allowed) => {
  if (allowed) return;
  stopDrawing();
  clearReview(snapshotReview);
  clearReview(nativeReview);
});

function updatePreviewStatus(seq, ready) {
  if (seq !== selected.value?.seq) return;
  previewReady.value = ready;
  if (!ready) {
    if (!interactive.value) stopDrawing();
    clearReview(snapshotReview);
  }
}

function showEvidence(index) {
  openEvidence.value = openEvidence.value === index ? null : index;
}

function evidenceCenter(annotation) {
  return annotation.line ? (annotation.line.y1 + annotation.line.y2) / 2 : annotation.y + annotation.h / 2;
}

function evidencePosition(annotation) {
  const percent = (value) => (value * 100).toFixed(1) + '%';
  if (annotation.line) {
    const { x1, y1, x2, y2 } = annotation.line;
    return '线段起点（' + percent(x1) + '，' + percent(y1) + '），终点（' + percent(x2) + '，' + percent(y2) + '）';
  }
  const { x, y, w, h } = annotation;
  return '框左上角（' + percent(x) + '，' + percent(y) + '），宽 ' + percent(w) + '，高 ' + percent(h);
}

function normalizeRoute(value) {
  if (typeof value !== 'string' || value.length > 1024 || (value && !value.startsWith('#/'))) return null;
  if (/[\u0000-\u001f\u007f]/.test(value) || routeEncoder.encode(value).length > 1024) return null;
  return value.split('?', 1)[0];
}

function validAnchor(value) {
  return typeof value === 'string' && value.length <= 256 && anchorPath.test(value);
}

function validBox({ x, y, w, h }) {
  return [x, y, w, h].every(Number.isFinite) && x >= 0 && y >= 0 && w > 0 && h > 0 && x + w <= 1 && y + h <= 1;
}

function nativeGeometry({ x, y, w, h, preview: { route, anchor } }) {
  return { x, y, w, h, preview: { route, anchor } };
}

function hasNativeLocation(annotation) {
  return interactive.value && !annotation.line && annotation.preview &&
    normalizeRoute(annotation.preview.route) === annotation.preview.route &&
    validAnchor(annotation.preview.anchor) && validBox(annotation);
}

function clearLocation() {
  clearTimeout(locationTimeout);
  locationRequest = null;
  locationStatus.value = '';
}

function finishLocation(id, found, offsetY) {
  if (locationRequest?.id !== id) return;
  if (!found) {
    clearLocation();
    locationStatus.value = '无法在当前原型中定位这条批注';
    return;
  }
  const frame = nativeFrame.value;
  if (!frame || !Number.isFinite(offsetY) || offsetY < 0 || offsetY > frame.clientHeight) return;
  clearTimeout(locationTimeout);
  locationRequest.found = true;
  locationStatus.value = '已定位批注';

  if (nativeFullscreen.value) return;
  // 矮视口可能只显示 iframe 的一部分，按缩放后的视觉位置滚动工作台。
  const stage = frame.closest('.stage');
  const viewport = stage?.getBoundingClientRect();
  if (!viewport) return;
  const y = frame.getBoundingClientRect().top + (frame.clientTop + offsetY) * nativeScale.value;
  if (y < viewport.top + 12 || y > viewport.bottom - 12) {
    stage.scrollBy({ top: y - (viewport.top + viewport.bottom) / 2, behavior: 'instant' });
  }
}

function locateAnnotation(annotation) {
  const frame = nativeFrame.value?.contentWindow;
  if (!frame || !canLocate.value || !hasNativeLocation(annotation)) return;
  clearLocation();
  const id = ++locationSequence;
  locationRequest = { id, route: annotation.preview.route };
  locationStatus.value = '正在定位批注…';
  locationTimeout = setTimeout(() => finishLocation(id, false), 4000);
  // 只传已保存的几何和路由，批注正文停留在工作台。
  frame.postMessage({ channel: ANNOTATION_CHANNEL, type: 'locate', id, mark: nativeGeometry(annotation) }, '*');
}

function syncNativeState() {
  if (!interactive.value || nativeRoute.value === null) return;
  // iframe 仅需要定位用的几何与页面标识，意见和工作台状态留在父页。
  const annotations = boxes.value.map(nativeGeometry);
  if (nativeReview.box) annotations.push({ ...nativeGeometry(nativeReview.box), draft: true });
  nativeFrame.value?.contentWindow?.postMessage({
    channel: ANNOTATION_CHANNEL, type: 'state', drawing: props.canWrite && drawing.value, annotations,
  }, '*');
}

watch([drawing, boxes, nativeRoute, () => nativeReview.box, () => props.canWrite], syncNativeState, { flush: 'post' });

function receiveNativeMessage(event) {
  const frameWindow = nativeFrame.value?.contentWindow;
  if (!interactive.value || !frameWindow || event.source !== frameWindow || event.origin !== 'null') return;
  const data = event.data;
  if (data?.channel !== ANNOTATION_CHANNEL) return;

  if (data.type === 'ready' || data.type === 'route') {
    if (data.type === 'ready' && selected.value?.seq != null) {
      markNativeFrameReady(selected.value.seq);
    }
    const route = normalizeRoute(data.route);
    if (route === null) return;
    if (route !== nativeRoute.value) {
      selectionRevision++;
      nativeRoute.value = route;
      if (!locationRequest || locationRequest.found) clearLocation();
      resetDrawing();
    } else if (data.type === 'ready') {
      syncNativeState();
    }
    return;
  }
  if (data.type === 'located') {
    if (locationRequest && (data.found === false || data.route === locationRequest.route)) {
      finishLocation(data.id, data.found === true, data.offsetY);
    }
    return;
  }

  if (!props.canWrite || saving.value || nativeRoute.value === null) return;
  if (data.type === 'cancel') {
    const currentPage = data.route === undefined || normalizeRoute(data.route) === nativeRoute.value;
    if (currentPage && (drawing.value || nativeReview.box)) void cancelDrawing();
  } else if (drawing.value && data.type === 'box' && normalizeRoute(data.route) === nativeRoute.value &&
      validAnchor(data.anchor) && validBox(data)) {
    const { x, y, w, h, anchor } = data;
    void finishBox({ x, y, w, h, preview: { route: nativeRoute.value, anchor } });
  }
}

function choose(event) {
  manualSelectionRevision++;
  requestedSeq.value = Number(event.target.value);
}

function stillInUnit(unit) {
  return !lifetime.signal.aborted && S.pbcId === unit;
}

function uploadTarget() {
  return { unit: props.unit, createdSeq: currentUnit()?.registrySeq };
}

function openPicker(input) {
  // 文件选择器打开期间，账本可能已作废并重新登记同名的单元。
  pickerTarget = uploadTarget();
  input?.click();
}

async function upload(event, delivery = false) {
  const input = event.currentTarget;
  const file = input.files?.[0];
  input.value = '';
  const { unit, createdSeq } = pickerTarget || uploadTarget();
  pickerTarget = null;
  if (!file || uploading.value || !props.canWrite || (delivery && !props.canUploadDelivery)) return;

  const revision = manualSelectionRevision;
  uploadError.value = '';
  lastUploadAssetWarning.value = '';
  lastUploadMissingAssets.value = [];
  uploading.value = true;
  try {
    if (file.size > MAX_PROTOTYPE_IMPORT_BYTES) throw new Error('原型文件不能超过 20 MiB');
    const looksLikeZip = /\.zip$/i.test(file.name) || file.type === 'application/zip';
    const looksLikePDF = !delivery && !looksLikeZip && (file.type === 'application/pdf' || /\.pdf$/i.test(file.name) ||
      await file.slice(0, 5).text() === '%PDF-');
    if (looksLikePDF) {
      try {
        const { renderPDFPage } = await import('../prototypePDF.js');
        await renderPDFPage(file, document.createElement('canvas'), lifetime.signal, { validate: true });
      } catch (e) {
        throw new Error('PDF 首页无法预览。' + e.message);
      }
    }
    if (!stillInUnit(unit) || !S.acts.includes('acceptProto')) return;
    const imported = await api.importPrototype(unit, file, createdSeq, delivery);
    // 等服务端投影读到该序号再预览；期间用户手动选的历史文件优先。
    if (stillInUnit(unit) && (!createdSeq || currentUnit()?.registrySeq === createdSeq)) {
      if (revision === manualSelectionRevision) requestedSeq.value = imported.seq;
      if (imported?.relativeAssetsWarning) {
        lastUploadAssetWarning.value = imported.relativeAssetsWarning;
      }
      if (Array.isArray(imported?.missingAssets) && imported.missingAssets.length) {
        lastUploadMissingAssets.value = imported.missingAssets;
      }
      toast(
        delivery
          ? (looksLikeZip ? '已解压内联 .zip 并上传交付原型 ' + imported.deliveryVersion : '已上传交付原型 ' + imported.deliveryVersion)
          : (looksLikeZip ? '已解压内联 .zip 原型包并导入' : '原型已导入'),
        'ok',
      );
    }
    await (typeof refreshUnit === 'function' ? refreshUnit({ syncGlobalBg: true }) : refresh());
  } catch (e) {
    if (stillInUnit(unit)) uploadError.value = e.message;
  } finally {
    uploading.value = false;
  }
}

const clamp = (value) => Math.max(0, Math.min(1, value));

function pointFromPointer(event) {
  const bounds = overlay.value.getBoundingClientRect();
  return {
    x: clamp((event.clientX - bounds.left) / bounds.width),
    y: clamp((event.clientY - bounds.top) / bounds.height),
  };
}

function boxFromCorners(point) {
  const box = {
    x: Math.min(start.x, point.x),
    y: Math.min(start.y, point.y),
    w: Math.abs(start.x - point.x),
    h: Math.abs(start.y - point.y),
  };
  return validBox(box) ? box : null;
}

async function finishBox(box) {
  review.value.box = box;
  stopDrawing();
  await nextTick();
  note.value?.focus();
}

function pointerDown(event) {
  if (!drawing.value || pointerId !== null || event.button !== 0 || !event.isPrimary) return;
  pointerId = event.pointerId;
  cursor.value = null;
  start = pointFromPointer(event);
  overlay.value.setPointerCapture(pointerId);
  event.preventDefault();
}

function pointerMove(event) {
  if (pointerId === event.pointerId) snapshotReview.box = boxFromCorners(pointFromPointer(event));
}

function pointerUp(event) {
  if (pointerId !== event.pointerId) return;
  const box = boxFromCorners(pointFromPointer(event));
  pointerId = null;
  start = null;
  snapshotReview.box = box;
  if (box) void finishBox(box);
}

function cancelPointer(event) {
  if (pointerId !== event.pointerId) return;
  pointerId = null;
  start = null;
  snapshotReview.box = null;
}

const keyDirections = { ArrowLeft: [-1, 0], ArrowRight: [1, 0], ArrowUp: [0, -1], ArrowDown: [0, 1] };

function drawWithKeyboard(event, top, bottom) {
  if (!drawing.value || pointerId !== null) return;
  const point = cursor.value || { x: 0.5, y: 0.5 };
  const y = cursor.value ? Math.min(bottom, Math.max(top, point.y)) : (top + bottom) / 2;
  const direction = keyDirections[event.key];
  if (direction) {
    const step = event.shiftKey ? 0.01 : 0.05;
    cursor.value = {
      x: clamp(point.x + direction[0] * step),
      y: Math.max(top, Math.min(bottom, y + direction[1] * step * (bottom - top))),
    };
    if (start) snapshotReview.box = boxFromCorners(cursor.value);
  } else if (event.key === 'Enter' || event.key === ' ') {
    const end = { x: point.x, y };
    if (start) {
      const box = boxFromCorners(end);
      if (box) void finishBox(box);
    } else {
      start = end;
      cursor.value = end;
    }
  } else if (event.key === 'Escape') {
    cancelDrawing();
  } else {
    return;
  }
  event.preventDefault();
}

async function toggleDrawing(event) {
  drawButton = event.currentTarget;
  if (drawing.value) {
    cancelDrawing();
    return;
  }
  resetDrawing();
  drawing.value = true;
  if (!interactive.value) {
    await nextTick();
    overlay.value?.focus({ preventScroll: true });
  }
}

async function cancelDrawing() {
  resetDrawing();
  await nextTick();
  drawButton?.focus({ preventScroll: true });
}

async function save() {
  const target = review.value;
  const opinion = target.text.trim();
  if (!opinion || !target.box || drawing.value || !props.canWrite || saving.value || !selected.value) return;
  const unit = props.unit;
  if (!stillInUnit(unit)) return;
  const revision = selectionRevision;
  const body = { importSeq: selected.value.seq, ...target.box, text: opinion };
  saving.value = true;
  target.error = '';
  let saved = false;
  try {
    await api.addAnnotation(body, unit);
    saved = true;
    if (stillInUnit(unit) && revision === selectionRevision) {
      resetDrawing();
      toast('批注已记录', 'ok');
    }
    await refresh();
  } catch (e) {
    if (stillInUnit(unit) && revision === selectionRevision) target.error = e.message;
  } finally {
    saving.value = false;
    await nextTick();
    if (saved && stillInUnit(unit) && revision === selectionRevision) drawButton?.focus({ preventScroll: true });
  }
}
</script>

<template>
  <slot name="header" :show-draw="canWrite && !!selected" :can-draw="readyToDraw && !saving"
    :drawing="drawing" :toggle-drawing="toggleDrawing" />
  <section v-if="canWrite || selected || loading || loadError" aria-labelledby="prototype-import-heading" class="card imported-prototype">
    <div class="ch import-toolbar">
      <h3 id="prototype-import-heading">{{ canUploadDelivery ? '原型上传与预览' : '导入原型评审' }}</h3>
      <span v-if="selected" class="tag">{{ interactive ? '交互预览' : '只读预览' }}</span>
      <span v-if="selected?.deliveryVersion" class="tag">交付上传 {{ selected.deliveryVersion }}</span>
      <span class="spacer" />
      <template v-if="canWrite && viewState !== 'loading'">
        <span class="small muted import-formats-hint" data-testid="prototype-upload-formats">支持 .html / .zip / 图片 / PDF</span>
        <template v-if="canUploadDelivery">
          <input ref="deliveryInput" data-testid="prototype-delivery-input" type="file" hidden
            aria-label="交付原型文件" accept=".html,.zip,text/html,application/zip" @change="upload($event, true)" @cancel="pickerTarget = null" />
          <button type="button" class="btn primary small" :disabled="uploading" @click="openPicker(deliveryInput)">上传交付原型</button>
        </template>
        <input ref="fileInput" data-testid="prototype-import-input" type="file" hidden
          aria-label="导入原型文件" accept=".png,.jpeg,.jpg,.pdf,.html,.htm,.zip,image/png,image/jpeg,application/pdf,text/html,application/zip"
          @change="upload" @cancel="pickerTarget = null" />
        <button type="button" class="btn small" :disabled="uploading" @click="openPicker(fileInput)">导入原型</button>
      </template>
    </div>
    <p v-if="uploading" role="status" class="small muted import-message">正在处理原型文件…</p>
    <p v-if="uploadError" role="alert" class="import-error import-message">{{ uploadError }}</p>
    <div v-if="activeRelativeAssetsWarning" role="status" class="import-relative-warning small" data-testid="prototype-relative-assets-warning">
      <strong>相对资源未内联提示：</strong>{{ activeRelativeAssetsWarning }}
      <span v-if="activeMissingAssets.length" class="mono import-missing-list" data-testid="prototype-missing-assets">
        （{{ activeMissingAssets.join('、') }}）
      </span>
    </div>
    <div v-if="viewState === 'loading'" class="import-skeleton" role="status" aria-busy="true" data-testid="prototype-loading-skeleton">
      <div class="import-skeleton-head">
        <span class="proto-spinner" aria-hidden="true" />
        <span class="small muted">正在加载原型与版本信息…</span>
      </div>
      <div class="import-skeleton-controls">
        <span class="import-skel-bar" style="width: 220px; height: 28px" />
        <span class="import-skel-bar" style="width: 140px; height: 28px" />
      </div>
      <div class="import-skeleton-stage">
        <span class="import-skel-bar" style="width: 34%; height: 18px" />
        <span class="import-skel-bar" style="width: 82%; height: 14px" />
        <span class="import-skel-bar" style="width: 68%; height: 14px" />
        <div class="import-skeleton-cards">
          <span class="import-skel-block" />
          <span class="import-skel-block" />
          <span class="import-skel-block" />
        </div>
      </div>
    </div>
    <div v-else-if="viewState === 'error'" class="row wrap import-message" role="alert" style="gap: 8px; align-items: center" data-testid="prototype-load-error">
      <span class="small import-error">单元原型状态读取失败，请重试。</span>
      <button type="button" class="btn small" data-testid="prototype-load-retry" @click="emit('retry')">重新加载</button>
    </div>
    <p v-else-if="viewState === 'empty'" class="small muted import-message" data-testid="prototype-empty-guide">
      <template v-if="canUploadDelivery">交付原型支持单文件 .html 或含相对静态资源的 .zip 包（自动安全内联）。</template>
      评审可导入 .html、.zip、PNG、JPEG 和 PDF，单文件上限 20 MiB。
    </p>

    <template v-if="selected">
      <div class="import-controls">
        <label class="import-history small muted">
          历史导入
          <select data-testid="prototype-import-select" :value="selected.seq" @change="choose">
            <option v-for="item in history" :key="item.seq" :value="item.seq">
              {{ item.deliveryVersion ? '交付上传 ' + item.deliveryVersion : '#' + item.seq }} {{ item.fileName }}
            </option>
          </select>
        </label>
        <div v-if="interactive" class="native-preview-controls">
          <label class="import-viewport small muted">
            预览视口
            <select data-testid="prototype-native-viewport" v-model="nativeViewportPreset">
              <option v-for="preset in NATIVE_VIEWPORT_PRESETS" :key="preset.id" :value="preset.id">
                {{ preset.label }}
              </option>
            </select>
          </label>
          <span v-if="nativeScaleLabel" class="tag native-scale-tag" data-testid="prototype-native-scale">{{ nativeScaleLabel }}</span>
          <button type="button" class="btn small" data-testid="prototype-native-fullscreen" @click="nativeFullscreen = true">
            全屏预览
          </button>
        </div>
      </div>
      <div class="small muted import-meta">
        <span>导入者 {{ selected.by === 'PA' ? 'PA 产品' : selected.by }}</span>
        <span>导入时间 {{ selected.at }}</span>
        <span v-if="selected.mediaType === 'application/pdf'">PDF 首页</span>
      </div>
      <p v-if="drawing && !nativeFullscreen" id="prototype-import-draw-help" class="small muted import-message">
        拖出矩形，或用方向键移动光标并按 Enter 依次确认两个对角。按 Esc 取消。
      </p>
      <div v-if="interactive" class="native-preview-shell" :class="{ 'is-fullscreen': nativeFullscreen }">
        <div v-if="nativeFullscreen" class="native-fullscreen-bar">
          <strong class="native-fullscreen-title">{{ selected.fileName }}</strong>
          <span class="tag">交互预览</span>
          <span v-if="nativeScaleLabel" class="tag">{{ nativeScaleLabel }}</span>
          <span class="spacer" />
          <label class="native-fullscreen-viewport small muted">
            视口
            <select v-model="nativeViewportPreset" aria-label="全屏预览视口">
              <option v-for="preset in NATIVE_VIEWPORT_PRESETS" :key="preset.id" :value="preset.id">
                {{ preset.label }}
              </option>
            </select>
          </label>
          <button v-if="canWrite" type="button" class="btn small" :class="{ primary: drawing }"
            :disabled="!readyToDraw || saving" :aria-pressed="drawing" @click="toggleDrawing">
            {{ drawing ? '框选中…（点此退出）' : '框选批注' }}
          </button>
          <button type="button" class="btn small" data-testid="prototype-native-exit-fullscreen" @click="nativeFullscreen = false">
            退出全屏
          </button>
        </div>
        <p v-if="nativeFullscreen && drawing" id="prototype-import-draw-help" class="small muted import-message">
          拖出矩形，或用方向键移动光标并按 Enter 依次确认两个对角。按 Esc 取消。
        </p>
        <div ref="nativeViewport" class="native-preview-viewport" :class="{ 'is-scaled': nativeScale < 1 }"
          data-testid="prototype-native-viewport-box">
          <div v-if="showNativeFrameMask" class="native-loading-mask" role="status" aria-live="polite" data-testid="prototype-native-loading">
            <span class="proto-spinner" aria-hidden="true" />
            <span class="small">正在渲染交互原型…</span>
          </div>
          <iframe :key="selected.seq" ref="nativeFrame" :title="selected.fileName + ' 的交互预览'"
            :src="api.nativePrototypeURL(unit, selected.seq)" :style="nativeFrameStyle"
            class="native-preview" :class="{ 'is-loaded': !showNativeFrameMask }" data-testid="prototype-native-frame"
            sandbox="allow-scripts allow-forms" referrerpolicy="no-referrer"
            @load="onNativeFrameLoad(selected.seq)" />
        </div>
        <form v-if="canWrite && nativeReview.box && !drawing" class="import-form" @submit.prevent="save">
          <div class="field">
            <label for="prototype-import-note">批注意见</label>
            <textarea id="prototype-import-note" ref="note" v-model="nativeReview.text" required :disabled="saving" />
          </div>
          <p v-if="nativeReview.error" role="alert" class="import-error import-message">{{ nativeReview.error }}</p>
          <div class="row">
            <button type="submit" class="btn primary small" :disabled="saving || !nativeReview.text.trim()">提交批注</button>
            <button type="button" class="btn small" :disabled="saving" @click="cancelDrawing">取消</button>
          </div>
        </form>
      </div>
      <template v-else>
        <PrototypeImportPreview :key="selected.seq" :unit="unit" :artifact="selected" @status="updatePreviewStatus"
          v-slot="{ top, bottom }">
          <svg
            ref="overlay"
            data-testid="prototype-import-lines"
            class="import-overlay"
            :class="{ 'is-drawing': drawing }"
            viewBox="0 0 1 1"
            preserveAspectRatio="none"
            :tabindex="drawing ? 0 : undefined"
            :role="drawing ? 'application' : undefined"
            :aria-hidden="drawing ? undefined : true"
            :aria-label="drawing ? '画框批注区域' : undefined"
            :aria-describedby="drawing ? 'prototype-import-draw-help' : undefined"
            @pointerdown="pointerDown"
            @pointermove="pointerMove"
            @pointerup="pointerUp"
            @pointercancel="cancelPointer"
            @lostpointercapture="cancelPointer"
            @keydown="drawWithKeyboard($event, top, bottom)"
          >
            <line v-for="(annotation, i) in lines" :key="i" v-bind="annotation.line" vector-effect="non-scaling-stroke" />
            <g data-testid="prototype-import-boxes">
              <rect v-for="(box, i) in boxes" :key="i" :x="box.x" :y="box.y" :width="box.w" :height="box.h"
                vector-effect="non-scaling-stroke" />
              <rect v-if="snapshotReview.box" :x="snapshotReview.box.x" :y="snapshotReview.box.y"
                :width="snapshotReview.box.w" :height="snapshotReview.box.h" class="draft-box"
                vector-effect="non-scaling-stroke" />
            </g>
            <path v-if="cursor" :d="'M ' + cursor.x + ' 0 V 1 M 0 ' + cursor.y + ' H 1'" vector-effect="non-scaling-stroke" />
          </svg>
        </PrototypeImportPreview>
        <form v-if="canWrite && snapshotReview.box && !drawing" class="import-form" @submit.prevent="save">
          <div class="field">
            <label for="prototype-import-note">批注意见</label>
            <textarea id="prototype-import-note" ref="note" v-model="snapshotReview.text" required :disabled="saving" />
          </div>
          <p v-if="snapshotReview.error" role="alert" class="import-error import-message">{{ snapshotReview.error }}</p>
          <div class="row">
            <button type="submit" class="btn primary small" :disabled="saving || !snapshotReview.text.trim()">提交批注</button>
            <button type="button" class="btn small" :disabled="saving" @click="cancelDrawing">取消</button>
          </div>
        </form>
      </template>

      <section aria-labelledby="prototype-review-notes" class="review-notes">
        <h3 id="prototype-review-notes">评审批注（{{ importAnnotations.length }}）</h3>
        <p v-if="interactive" role="status" class="small muted location-status">{{ locationStatus }}</p>
        <p v-if="!importAnnotations.length" class="small muted import-message">当前导入版本暂无批注。</p>
        <ul v-else class="import-annotations" aria-labelledby="prototype-review-notes">
          <li v-for="(annotation, i) in importAnnotations" :key="i" class="review-note">
            <div class="anno-item">
              <button v-if="hasNativeLocation(annotation)" type="button" class="annotation-locate"
                title="跳转并定位批注" :disabled="!canLocate" @click="locateAnnotation(annotation)">
                {{ annotation.text }}
              </button>
              <span v-else>{{ annotation.text }}</span>
              <span class="small muted">{{ annotation.by }} · {{ annotation.at }}</span>
              <span v-if="annotation.preview" class="small muted">{{ annotation.preview.route || '首页' }}</span>
              <button v-if="interactive && !annotation.preview && (annotation.line || validBox(annotation))"
                type="button" class="btn small" :aria-expanded="openEvidence === i" @click="showEvidence(i)">
                {{ openEvidence === i ? '收起原始快照' : '查看原始位置' }}
              </button>
            </div>
            <div v-if="openEvidence === i" data-testid="prototype-annotation-evidence" class="annotation-evidence">
              <p class="small muted import-message">{{ evidencePosition(annotation) }}</p>
              <PrototypeImportPreview :key="selected.seq + ':' + i" :unit="unit" :artifact="selected"
                :focus-y="evidenceCenter(annotation)">
                <svg data-testid="prototype-import-lines" class="import-overlay" viewBox="0 0 1 1"
                  preserveAspectRatio="none" aria-hidden="true">
                  <line v-if="annotation.line" v-bind="annotation.line" vector-effect="non-scaling-stroke" />
                  <rect v-else :x="annotation.x" :y="annotation.y" :width="annotation.w" :height="annotation.h"
                    vector-effect="non-scaling-stroke" />
                </svg>
              </PrototypeImportPreview>
            </div>
          </li>
        </ul>
      </section>
    </template>
  </section>
</template>

<style scoped>
.imported-prototype { display: grid; grid-template-columns: minmax(0, 1fr); gap: 9px; }
.native-preview-shell { display: grid; grid-template-columns: minmax(0, 1fr); gap: 9px; min-width: 0; }
.native-preview-shell.is-fullscreen {
  position: fixed;
  inset: 0;
  z-index: 70;
  display: flex;
  flex-direction: column;
  gap: 8px;
  padding: 10px 14px 14px;
  background: var(--bg-0);
}
.native-fullscreen-bar {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: 8px;
  padding: 6px 10px;
  border: 1px solid var(--line-c);
  border-radius: 8px;
  background: var(--bg-card);
}
.native-fullscreen-title { font-size: 13px; font-weight: 600; color: var(--tx-1); }
.native-fullscreen-viewport { display: inline-flex; align-items: center; gap: 6px; }
.native-fullscreen-viewport select { width: auto; }
.native-preview-viewport {
  position: relative;
  width: 100%;
  height: clamp(520px, 72vh, 880px);
  overflow-x: auto;
  overflow-y: hidden;
  border: 1px solid var(--line-g);
  border-radius: 8px;
  background: #fff;
}
.native-preview-viewport.is-scaled {
  overflow: hidden;
}
.native-preview-shell.is-fullscreen .native-preview-viewport {
  flex: 1;
  min-height: 0;
  height: auto;
}
.native-preview {
  display: block;
  width: 100%;
  height: 100%;
  scroll-margin-block-start: 8px;
  border: 0;
  background: #fff;
  transform-origin: top left;
  opacity: 0;
  transition: opacity 0.22s ease;
}
.native-preview.is-loaded {
  opacity: 1;
}
.native-loading-mask {
  position: absolute;
  inset: 0;
  z-index: 4;
  display: flex;
  align-items: center;
  justify-content: center;
  gap: 8px;
  background: color-mix(in srgb, var(--bg-card) 88%, transparent);
  backdrop-filter: blur(2px);
  color: var(--tx-2);
}
.import-skeleton {
  display: flex;
  flex-direction: column;
  gap: 12px;
  padding: 6px 2px 4px;
}
.import-skeleton-head {
  display: flex;
  align-items: center;
  gap: 8px;
}
.import-skeleton-controls {
  display: flex;
  justify-content: space-between;
  flex-wrap: wrap;
  gap: 8px;
}
.import-skeleton-stage {
  display: flex;
  flex-direction: column;
  gap: 10px;
  padding: 18px;
  min-height: 300px;
  border: 1px solid var(--line-e);
  border-radius: 8px;
  background: var(--bg-inset);
}
.import-skeleton-cards {
  display: grid;
  grid-template-columns: repeat(3, minmax(0, 1fr));
  gap: 12px;
  margin-top: 8px;
  flex: 1;
}
.import-skel-bar,
.import-skel-block {
  display: block;
  border-radius: 6px;
  background: linear-gradient(90deg, var(--bg-card) 25%, var(--bg-el) 50%, var(--bg-card) 75%);
  background-size: 200% 100%;
  animation: import-proto-shimmer 1.4s ease-in-out infinite;
}
.import-skel-block {
  min-height: 140px;
}
.proto-spinner {
  display: inline-block;
  width: 14px;
  height: 14px;
  border-radius: 50%;
  border: 2px solid color-mix(in srgb, var(--accent) 25%, var(--line-c));
  border-top-color: var(--accent);
  animation: import-proto-spin 0.75s linear infinite;
}
@keyframes import-proto-shimmer {
  0% { background-position: 200% 0; }
  100% { background-position: -200% 0; }
}
@keyframes import-proto-spin {
  to { transform: rotate(360deg); }
}
.native-preview-viewport.is-scaled .native-preview {
  position: absolute;
  inset: 0;
}
.import-toolbar { flex-wrap: wrap; margin: 0; }
.import-controls { display: flex; align-items: end; justify-content: space-between; flex-wrap: wrap; gap: 8px 14px; }
.import-history { width: min(100%, 340px); }
.import-history select, .import-viewport select { display: block; margin-top: 3px; }
.native-preview-controls { display: flex; align-items: end; flex-wrap: wrap; gap: 8px; }
.import-viewport { width: 152px; }
.native-scale-tag { margin-bottom: 3px; font-variant-numeric: tabular-nums; }
.native-preview-controls .btn { margin-bottom: 1px; }
.import-meta { display: flex; flex-wrap: wrap; gap: 2px 14px; }
.import-message { margin: 0; }
.import-error { color: var(--err-3); }
.import-formats-hint { white-space: nowrap; }
.import-relative-warning {
  margin: 0;
  padding: 7px 10px;
  border-radius: 7px;
  border: 1px solid color-mix(in srgb, var(--warn, #d97706) 45%, var(--line-c));
  background: color-mix(in srgb, var(--warn, #d97706) 10%, var(--bg-card));
  color: var(--tx-2);
  line-height: 1.5;
}
.import-missing-list {
  color: var(--tx-6);
  word-break: break-all;
}
.import-overlay {
  position: absolute;
  inset: 0;
  width: 100%;
  height: 100%;
  pointer-events: none;
}
.import-overlay.is-drawing { pointer-events: auto; touch-action: none; cursor: crosshair; }
.import-overlay line { stroke: #8b36e4; stroke-width: 3; stroke-linecap: round; }
.import-overlay rect { fill: rgb(139 54 228 / 12%); stroke: #8b36e4; stroke-width: 2; }
.import-overlay .draft-box { stroke-dasharray: 5 3; }
.import-overlay path { stroke: #8b36e4; stroke-width: 1; stroke-dasharray: 3 3; }
.import-overlay:focus-visible { outline: 2px solid var(--accent); outline-offset: -2px; }
.import-history select:focus-visible,
.import-viewport select:focus-visible,
.native-fullscreen-viewport select:focus-visible { outline: 2px solid var(--accent); outline-offset: 1px; }
.import-form { max-width: 560px; }
.review-notes { border-top: 1px solid var(--line-e); padding-top: 9px; }
.review-notes h3 { margin: 0 0 6px; }
.location-status { margin: 0 0 6px; }
.location-status:empty { margin: 0; }
.annotation-locate {
  padding: 0;
  border: 0;
  background: none;
  color: var(--accent);
  font: inherit;
  text-align: start;
  text-decoration: underline;
  cursor: pointer;
}
.annotation-locate:focus-visible { outline: 2px solid var(--accent); outline-offset: 2px; }
.annotation-locate:disabled { color: var(--muted); cursor: default; }
.annotation-evidence { margin: 6px 0 10px; }
.import-annotations { list-style: none; margin: 0; padding: 0; overflow-wrap: anywhere; }
.import-annotations .anno-item { align-items: baseline; flex-wrap: wrap; }
</style>
