// 分批放量的展示层纯函数（Gitee #IL2RJ2）。
//
// 判定与比例全部来自服务端：放量比例从进度事实算（store.CanaryStatus），页面只把结论换成一句话。
// 这里只有两件事是页面自己的：
//   1. 把「每批占比」换成每批放哪些单元——接口收的也是这两者之一，页面要能在选之前给人看；
//   2. 说清哪些目标不能分批。理由与后端 canaryRejectReason 同源，不能让按钮这么说、接口那么说。
//
// 约定同 blueprint.js：不重新判一遍服务端的结论，缺证据就说「判不了」。

// canaryBatchLabel 把「这批放哪些单元」拼成一句话。
export function canaryBatchLabel(names) {
  if (!names || !names.length) return '没有单元';
  return names.join('、');
}

// canaryTargetBlocked 说明这个环境为什么不能分批：只有本机进程部署能分批。
//
// 远端目标（GitLab SIT / SSH）每批只支持一个可执行 PBC、一次换整份，没有按比例切流量的能力。
// provider 取自编排接口给出的 sitBackend（gitlab / ssh），空 = 本机进程。
export function canaryTargetBlocked(env, provider) {
  if (!provider) return '';
  const name = provider === 'ssh' ? '远端 SSH' : 'GitLab SIT';
  return `${env} 走的是${name}目标，每批只支持一个可执行 PBC，没有按比例切流量的能力，分批放量在它上面还不支持；请改用全量`;
}

// canaryPlanFromPercents 把「每批累计占比」切成每批的单元列表。
//
// 切法与后端 parseCanary 一致：向上取整（小项目勾 2 个单元、配 10% 也要切出一个真批次），
// 顺序就是勾选顺序。返回 { ok, batches:[{percent,units}], error }。
// 页面先按它显示、再原样把同样的占比发给接口，双方算出来的批次划分才是一份。
export function canaryPlanFromPercents(percents, unitIds) {
  const ids = unitIds || [];
  const batches = [];
  let taken = 0;
  for (let i = 0; i < percents.length; i += 1) {
    const percent = Number(percents[i]);
    if (!Number.isFinite(percent) || percent <= 0 || percent > 100) {
      return { ok: false, batches: [], error: `第 ${i + 1} 批的占比要填 1–100 之间的整数` };
    }
    const want = Math.min(ids.length, Math.ceil((percent * ids.length) / 100));
    if (want <= taken) {
      return { ok: false, batches: [], error: `第 ${i + 1} 批的占比要让这一批比上一批多放出单元（累计占比必须递增）` };
    }
    const units = ids.slice(taken, want);
    batches.push({ percent, units });
    taken = want;
  }
  if (taken < ids.length) {
    return { ok: false, batches: [], error: '分批没有覆盖全部勾选的单元：最后一批要放到 100%' };
  }
  return { ok: true, batches, error: '' };
}

const CANARY_BATCH_STATUS = {
  deployed: { text: '已放量', tone: 't-ok' },
  failed: { text: '未通过', tone: 't-err' },
  partial: { text: '起来一部分', tone: 't-warn' },
  pending: { text: '未开始', tone: 't-gray' },
  defined: { text: '仅定义制品', tone: 't-info' },
};

export function canaryBatchStatus(status) {
  return CANARY_BATCH_STATUS[status] || { text: '判不了', tone: 't-gray' };
}

// canarySummary 是历史批次那一行的放量口径。
//
// 三种「灰度」必须分得开：
//   - 真分批且账本有比例 → 「分批 · 已放量 N/M（P%）」；
//   - 真分批但算不出比例（例如只有定义制品）→ 「分批 · 判不了」+ 原因；
//   - 早年那种「选了灰度但其实一次性全上」→ 「早年灰度未分批」，不冒充成已分批。
export function canarySummary(batch) {
  if (!batch) return { text: '判不了', tone: 't-gray', title: '没有批次可读' };
  if (batch.mode !== 'gray') return { text: '全量', tone: 't-gray', title: '' };
  const status = batch.canaryStatus;
  if (!status) {
    return {
      text: '早年灰度未分批',
      tone: 't-gray',
      title: '这是早期批次留下的记录：当时灰度没有真正分批放量，一次性全上了',
    };
  }
  if (!status.known) {
    return {
      text: '分批 · 判不了',
      tone: 't-warn',
      title: status.reason || '账本里没有可用来算放量比例的证据',
    };
  }
  return {
    text: `分批 · 已放量 ${status.deployed}/${status.total}（${status.percent}%）`,
    tone: status.deployed === status.total ? 't-ok' : 't-warn',
    title: status.reason || '',
  };
}

// canaryBatchLines 是「逐批结果」的展示行：第几批、放了谁、什么状态。
export function canaryBatchLines(batch) {
  const status = (batch && batch.canaryStatus) || null;
  if (!status || !status.batches) return [];
  return status.batches.map((b) => ({
    index: b.index,
    units: b.units || [],
    status: b.status,
    text: canaryBatchStatus(b.status).text,
    tone: canaryBatchStatus(b.status).tone,
    detail: b.total > 0 ? `${b.deployed}/${b.total}` : '无进程',
  }));
}
