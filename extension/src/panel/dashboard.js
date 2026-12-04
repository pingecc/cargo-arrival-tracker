// 工作台页：数据来自后端工作台接口；插件只对「后端查不到的航司」做浏览器补查。
//
// 落地口径、分批、状态与 Web 工作台完全一致（后端算好的），面板只负责展示与操作。

import {
  state, call, runBackend, backend, icon, esc, safeUrl, toast, confirmDialog,
  openModal, registerActions,
} from './core.js';
import * as F from './format.js';
import { mapList, mapShipment } from './model.js';
import { openAddDialog, openImportDialog } from './import.js';

const STATUS_FILTERS = [
  { id: 'all', label: '全部' },
  { id: 'active', label: '在跟' },
  { id: 'split', label: '分批' },
  { id: 'landed', label: '已落地' },
  { id: 'error', label: '异常' },
  { id: 'paused', label: '已暂停' },
];

const SORTS = [
  { id: 'urgent', label: '紧急优先' },
  { id: 'checked', label: '最近查询' },
  { id: 'arrival', label: '落地时间' },
  { id: 'created', label: '新增时间' },
  { id: 'awb', label: '提单号' },
];

export function meta() {
  const counts = state.list?.counts ?? state.summary?.counts ?? {};
  const total = counts.total ?? 0;
  return {
    title: '工作台',
    subtitle: total
      ? `共 ${total} 票 · 在跟 ${counts.active ?? 0} · 已落地 ${counts.landed ?? 0} · 异常 ${counts.error ?? 0}`
      : '数据来自后端工作台；插件负责后端查不到的航司',
  };
}

export function actions() {
  return `
    <button class="btn btn-ghost btn-sm" type="button" data-action="refresh-all" title="让后端立即刷新全部在跟提单">
      ${icon('refresh')}<span>立即刷新</span>
    </button>
    <button class="btn btn-sm" type="button" data-action="export-excel">
      ${icon('download')}<span>导出 Excel</span>
    </button>
    <button class="btn btn-sm" type="button" data-action="open-import">
      ${icon('upload')}<span>导入 Excel</span>
    </button>
    <button class="btn btn-primary btn-sm" type="button" data-action="open-add">
      ${icon('plus')}<span>新增提单</span>
    </button>
  `;
}

// ---------------------------------------------------------------------------
// 渲染
// ---------------------------------------------------------------------------

function shellHtml() {
  return `
    <section class="kpis" id="kpis"></section>
    <div class="toolbar">
      <div class="chips" id="statusChips"></div>
      <div class="spacer"></div>
      <div class="search-box">
        ${icon('search')}
        <input id="searchInput" type="search" placeholder="搜索提单号 / 航司 / 备注" autocomplete="off"
               data-input-action="search" value="${esc(state.filter.query)}">
        <kbd>Ctrl K</kbd>
      </div>
      <select class="select" id="sortSelect" data-change-action="sort" title="排序">
        ${SORTS.map((item) => `<option value="${item.id}" ${state.filter.sort === item.id ? 'selected' : ''}>${item.label}</option>`).join('')}
      </select>
      <select class="select" id="pageSizeSelect" data-change-action="page-size" title="每页条数">
        ${[20, 50, 100].map((size) => `<option value="${size}" ${state.filter.pageSize === size ? 'selected' : ''}>${size} 条/页</option>`).join('')}
      </select>
    </div>
    <div id="bulkBar"></div>
    <div class="card" id="tableCard"></div>
  `;
}

function kpisHtml(counts) {
  const items = [
    { filter: 'all', label: '全部提单', hint: '后端跟踪表全部', value: counts.total ?? 0, tone: 'blue', icon: 'layers' },
    { filter: 'active', label: '在跟', hint: '还没落地，继续复查', value: counts.active ?? 0, tone: 'info', icon: 'clock' },
    { filter: 'split', label: '分批', hint: '同一票分多趟走', value: counts.split ?? 0, tone: 'violet', icon: 'layers' },
    { filter: 'landed', label: '已落地', hint: `今日落地 ${counts.todayLanded ?? 0} 票`, value: counts.landed ?? 0, tone: 'ok', icon: 'check' },
    { filter: 'error', label: '异常', hint: '最近一次查询失败', value: counts.error ?? 0, tone: 'danger', icon: 'alert' },
  ];
  return items.map((item) => `
    <button class="kpi kpi-${item.tone} ${state.filter.status === item.filter ? 'is-active' : ''}"
            type="button" data-action="set-filter" data-filter="${item.filter}">
      <span class="kpi-label">${icon(item.icon)}${item.label}</span>
      <span class="kpi-value">${item.value}</span>
      <span class="kpi-hint">${item.hint}</span>
    </button>
  `).join('');
}

function chipsHtml(counts) {
  const map = {
    all: counts.total ?? 0,
    active: counts.active ?? 0,
    split: counts.split ?? 0,
    landed: counts.landed ?? 0,
    error: counts.error ?? 0,
    paused: counts.paused ?? 0,
  };
  return STATUS_FILTERS.map((item) => `
    <button class="chip ${state.filter.status === item.id ? 'is-active' : ''}" type="button"
            data-action="set-filter" data-filter="${item.id}">
      ${item.label}<span class="faint"> ${map[item.id] ?? 0}</span>
    </button>
  `).join('');
}

function rowHtml(shipment) {
  const status = F.statusInfo(shipment);
  const arrival = F.arrivalOf(shipment);
  const kindClass = `kind-${F.kindTone(arrival.kind)}`;
  const flight = shipment.batches?.[0]?.flightNo || shipment.batches?.at(-1)?.flightNo || '';
  const route = shipment.batches?.length
    ? F.routeText(shipment.batches[0].origin, shipment.batches.at(-1).destination)
    : '';
  const departure = shipment.batches?.[0]?.departureTime || '';
  const progress = state.progress[shipment.awb];
  const checked = state.selection.has(shipment.awb) ? 'checked' : '';
  const checking = shipment.checking || progress ? 'is-checking' : '';
  const isSplit = F.isSplitShipment(shipment);
  const splitText = F.batchText(shipment.batchCount, shipment.isSplit);
  const meta = [F.relativeTime(shipment.lastCheckedAt) + ' 查询', shipment.note].filter(Boolean).join(' · ');

  return `
    <tr class="${checked ? 'is-checked' : ''} ${checking}" data-action="open-detail" data-awb="${esc(shipment.awb)}">
      <td class="col-check">
        <input type="checkbox" ${checked} data-action="toggle-select" data-awb="${esc(shipment.awb)}" aria-label="选择">
      </td>
      <td>
        <div class="cell-awb">
          <span class="awb-code">${esc(shipment.awb)}</span>
          <span class="awb-note" title="${esc(shipment.note || '')}">${esc(meta)}</span>
        </div>
      </td>
      <td>
        <div class="cell-airline">
          <span class="airline-text" title="${esc(shipment.airlineName || '')}">${esc(F.mask(shipment.airlineName, '—'))}</span>
        </div>
      </td>
      <td>
        <div class="cell-flight">
          <span class="flight-no">${esc(F.flightText(flight))}</span>
          <span class="flight-sub">${esc(route || splitText)}</span>
        </div>
      </td>
      <td>
        <div class="cell-time">
          <span class="arrival-line">
            <span class="arrival-time">${esc(F.mask(arrival.time))}</span>
            ${arrival.kind ? `<em class="kind ${kindClass}">${esc(arrival.kind)}</em>` : ''}
          </span>
          <span class="time-sub">起飞 ${esc(F.mask(departure, '—'))}</span>
        </div>
      </td>
      <td>
        <div class="cell-status">
          <div class="status-row">
            <span class="status status-${status.tone}" title="${esc(status.hint || '')}">${esc(status.label)}</span>
            ${isSplit ? `<span class="badge badge-split" title="分批：${esc(splitText)}">分批</span>` : ''}
            ${isSplit ? `<span class="badge badge-notify-${shipment.lastNotifiedAt ? 'ok' : 'muted'}" title="${esc(shipment.lastNotifiedAt ? `最近通知 ${shipment.lastNotifiedAt}` : '还没有发过企微通知')}">${shipment.lastNotifiedAt ? '已通知' : '未通知'}</span>` : ''}
          </div>
          <span class="cell-sub">${esc(F.mask(shipment.status))}</span>
        </div>
      </td>
      <td class="col-actions">
        <div class="row-actions">
          ${isSplit ? `<button class="icon-btn" type="button" title="重新发送分批通知（带最新截图）" data-action="notify-now" data-awb="${esc(shipment.awb)}" data-event="split">${icon('bell', 'ico ico-sm')}</button>` : ''}
          <button class="icon-btn" type="button" title="插件查询（在浏览器里打航司页面）" data-action="local-query" data-awb="${esc(shipment.awb)}">${icon('globe', 'ico ico-sm')}</button>
          <button class="icon-btn" type="button" title="后端查询" data-action="refresh-one" data-awb="${esc(shipment.awb)}">${icon('refresh', 'ico ico-sm')}</button>
          <button class="icon-btn" type="button" title="暂停 / 恢复" data-action="toggle-shipment" data-awb="${esc(shipment.awb)}">
            ${icon(shipment.enabled ? 'pause' : 'play', 'ico ico-sm')}
          </button>
          <button class="icon-btn" type="button" title="删除" data-action="delete-one" data-awb="${esc(shipment.awb)}">${icon('trash', 'ico ico-sm')}</button>
        </div>
      </td>
    </tr>
  `;
}

function tableHtml(list) {
  if (!list?.items?.length) return emptyHtml();
  const allChecked = list.items.every((item) => state.selection.has(item.awb));
  return `
    <div class="table-wrap">
      <table class="data">
        <thead>
          <tr>
            <th class="col-check"><input type="checkbox" ${allChecked ? 'checked' : ''} data-action="toggle-select-all" aria-label="全选本页"></th>
            <th>提单号</th>
            <th>航司</th>
            <th>航班 · 航线</th>
            <th>起飞 → 落地</th>
            <th>状态</th>
            <th class="col-actions">操作</th>
          </tr>
        </thead>
        <tbody>${list.items.map(rowHtml).join('')}</tbody>
      </table>
    </div>
    ${pagerHtml(list)}
  `;
}

function emptyHtml() {
  const filtered = state.filter.query || state.filter.status !== 'all';
  if (filtered) {
    return `
      <div class="empty">
        <span class="empty-icon">${icon('search')}</span>
        <h3>没有匹配的提单</h3>
        <p>换个关键词，或点「全部」查看所有提单。</p>
        <div class="btn-row"><button class="btn" type="button" data-action="reset-filter">清空筛选</button></div>
      </div>`;
  }
  return `
    <div class="empty">
      <span class="empty-icon">${icon('inbox')}</span>
      <h3>后端跟踪表还是空的</h3>
      <p>可以把手上的提单号贴进来，或直接导入 Excel / CSV。后端能查的它会自己查；
         验证码 / 滑块 / 风控这类后端查不到的航司，插件会在你的浏览器里补查后回传。</p>
      <div class="btn-row">
        <button class="btn btn-primary" type="button" data-action="open-add">${icon('plus')}新增提单</button>
        <button class="btn" type="button" data-action="open-import">${icon('upload')}导入 Excel</button>
      </div>
    </div>`;
}

function pagerHtml(list) {
  const pages = Math.max(1, Math.ceil((list.total || 0) / (list.pageSize || 20)));
  const currentPage = list.page || 1;
  const buttons = [];
  const push = (page, label = String(page), active = false, disabled = false) => {
    buttons.push(`<button type="button" data-action="go-page" data-page="${page}"
      class="${active ? 'is-active' : ''}" ${disabled ? 'disabled' : ''}>${label}</button>`);
  };
  push(currentPage - 1, icon('chevron-left'), false, currentPage <= 1);
  const start = Math.max(1, currentPage - 2);
  const end = Math.min(pages, start + 4);
  for (let page = start; page <= end; page += 1) push(page, String(page), page === currentPage);
  if (end < pages) {
    buttons.push('<span class="faint">…</span>');
    push(pages, String(pages), false);
  }
  push(currentPage + 1, icon('chevron-right'), false, currentPage >= pages);
  return `
    <div class="table-foot">
      <span>共 ${list.total ?? 0} 条${list.total ? `，第 ${currentPage}/${pages} 页` : ''}</span>
      <span class="faint">${esc(state.filter.query ? `搜索「${state.filter.query}」` : '')}</span>
      <div class="pager">${buttons.join('')}</div>
    </div>
  `;
}

function bulkBarHtml() {
  const count = state.selection.size;
  if (!count) return '';
  return `
    <div class="toolbar" style="border-color:#bfd4ff;background:#f5f9ff">
      <span class="small">已选 <strong>${count}</strong> 条</span>
      <button class="btn btn-sm" type="button" data-action="refresh-selected">${icon('refresh')}刷新所选</button>
      <button class="btn btn-sm" type="button" data-action="delete-selected">${icon('trash')}删除所选</button>
      <button class="btn btn-sm btn-ghost" type="button" data-action="clear-selection">取消选择</button>
    </div>`;
}

function renderList() {
  const counts = state.list?.counts ?? state.summary?.counts ?? {};
  document.getElementById('kpis').innerHTML = kpisHtml(counts);
  document.getElementById('statusChips').innerHTML = chipsHtml(counts);
  document.getElementById('bulkBar').innerHTML = bulkBarHtml();
  const card = document.getElementById('tableCard');
  const scrollTop = card.querySelector('.table-wrap')?.scrollTop ?? 0;
  card.innerHTML = tableHtml(state.list);
  const wrap = card.querySelector('.table-wrap');
  if (wrap) wrap.scrollTop = scrollTop;
}

// ---------------------------------------------------------------------------
// 数据
// ---------------------------------------------------------------------------

async function loadList({ silent = false } = {}) {
  const raw = await runBackend((config) => backend.list(config, state.filter));
  state.list = mapList(raw);
  renderList();
  if (!silent) {
    document.getElementById('pageSubtitle').textContent = meta().subtitle;
  }
}

export async function mount(host) {
  host.innerHTML = shellHtml();
  await loadList();
}

export async function refresh({ silent = false } = {}) {
  await loadList({ silent });
  if (state.drawerAWB) await renderDrawer(state.drawerAWB, { keepScroll: true });
}

// ---------------------------------------------------------------------------
// 详情抽屉
// ---------------------------------------------------------------------------

function batchCardHtml(batch) {
  const failed = batch.ok === false;
  const kindClass = `kind-${F.kindTone(batch.arrivalKind)}`;
  return `
    <div class="batch-card ${failed ? 'is-failed' : ''}">
      <div class="batch-top">
        ${batch.batchLabel ? `<span class="batch-label">${esc(batch.batchLabel)}</span>` : ''}
        <span class="batch-flight">${esc(F.flightText(batch.flightNo))}</span>
        <span class="batch-route">${esc(F.routeText(batch.origin, batch.destination))}</span>
        ${batch.pieces !== null && batch.pieces !== undefined ? `<span class="badge">${batch.pieces} 件</span>` : ''}
        ${batch.status ? `<span class="badge">${esc(batch.status)}</span>` : ''}
      </div>
      ${failed
        ? `<p class="batch-error">${esc(batch.error || '查询失败')}</p>`
        : `<div class="batch-times">
             <span>起飞 <b>${esc(F.mask(batch.departureTime))}</b></span>
             <span>落地 <b>${esc(F.mask(batch.arrivalTime))}</b></span>
             ${batch.arrivalKind ? `<em class="kind ${kindClass}">${esc(batch.arrivalKind)}</em>` : ''}
           </div>`}
    </div>
  `;
}

/** 详情里的企微通知：分批/落地各一条，可点「再通知」，有最新截图会自动带上。 */
function notifySectionHtml(shipment) {
  const split = F.isSplitShipment(shipment);
  if (!split && !shipment.landed) return '';

  const hasShot = (shipment.screenshots ?? []).length > 0;
  const rows = [];
  if (split) rows.push(['split', '分批通知']);
  if (shipment.landed) rows.push(['landed', '落地通知']);

  const body = rows.map(([event, label]) => {
    const state = F.notificationState(shipment, event);
    const tone = state.key === 'sent' ? 'ok' : (state.key === 'failed' ? 'danger' : 'muted');
    const when = state.at ? `${F.relativeTime(state.at)}${state.detail ? ` · ${state.detail}` : ''}` : '';
    return `
      <div class="notify-row">
        <div class="notify-main">
          <span class="notify-event">${esc(label)}</span>
          <span class="badge badge-notify-${tone}">${esc(state.label)}</span>
          <span class="small muted">${esc(when)}</span>
        </div>
        <button class="btn btn-sm" type="button" data-action="notify-now"
                data-awb="${esc(shipment.awb)}" data-event="${event}">
          ${icon('bell')}${state.key === 'none' ? '发送' : '再通知'}
        </button>
      </div>`;
  }).join('');

  return `
    <div class="section">
      <div class="section-head">
        <h3>企微通知</h3><span class="count">${rows.length}</span>
        <span class="spacer"></span>
      </div>
      ${body}
      <div class="form-hint">${hasShot ? '重新通知会带上最新一张航司截图。' : '当前没有截图，将用来源数据快照。'}</div>
    </div>`;
}

function drawerHtml(shipment) {
  const status = F.statusInfo(shipment);
  const arrival = F.arrivalOf(shipment);
  const kindClass = `kind-${F.kindTone(arrival.kind)}`;
  const progress = state.progress[shipment.awb];
  const source = safeUrl(shipment.sourceUrl);
  const shotList = shipment.screenshots ?? [];

  return `
    <div class="drawer-overlay" data-action="close-drawer"></div>
    <aside class="drawer" role="dialog" aria-label="提单详情">
      <header class="drawer-head">
        <div>
          <h2>${esc(shipment.awb)}</h2>
          <p>${esc(shipment.airlineName || '航司待识别')} · <span class="status status-${status.tone}">${esc(status.label)}</span></p>
        </div>
        <button class="icon-btn" type="button" data-action="close-drawer" aria-label="关闭">${icon('x')}</button>
      </header>
      <div class="drawer-body">
        ${progress ? `<div class="progress-line"><span class="spinner"></span>${esc(progress.message || '查询中…')}</div>` : ''}
        ${shipment.lastError ? `<div class="detail-error">最近一次查询失败：${esc(shipment.lastError)}</div>` : ''}

        <div class="hero">
          <div class="hero-top">
            <span class="hero-time">${esc(F.mask(arrival.time))}</span>
            ${arrival.kind ? `<em class="kind ${kindClass}">${esc(arrival.kind)}</em>` : ''}
            <span class="hero-label">${arrival.kind === '实际' ? '实际落地时间' : '落地时间（尚未实际落地）'}</span>
          </div>
          <div class="hero-meta">
            <span>航班 <strong>${esc(F.flightText(shipment.batches?.[0]?.flightNo))}</strong></span>
            <span>批次 <strong>${esc(F.batchText(shipment.batchCount, shipment.isSplit))}</strong></span>
            <span>件数 <strong>${esc(F.mask(shipment.pieces))}</strong></span>
            <span>最近查询 <strong>${esc(F.relativeTime(shipment.lastCheckedAt))}</strong></span>
          </div>
        </div>

        <div class="grid-2">
          <div class="field"><span class="field-label">航班状态</span><span class="field-value">${esc(F.mask(shipment.status))}</span></div>
          <div class="field"><span class="field-label">下次复查</span><span class="field-value">${esc(F.countdownText(shipment.nextCheckAt))}</span></div>
          <div class="field"><span class="field-label">首次添加</span><span class="field-value">${esc(F.mask(shipment.createdAt))}</span></div>
          <div class="field"><span class="field-label">最近成功</span><span class="field-value">${esc(F.mask(shipment.lastSuccessAt))}</span></div>
          <div class="field"><span class="field-label">失败次数</span><span class="field-value">${shipment.failureCount ?? 0}</span></div>
          <div class="field"><span class="field-label">数据来源</span><span class="field-value">${
            source ? `<a href="${esc(source)}" target="_blank" rel="noreferrer">打开航司页面</a>` : '—'
          }</span></div>
          <div class="field" style="grid-column:1/-1">
            <span class="field-label">备注</span>
            <span class="field-value">${esc(F.mask(shipment.note))}</span>
          </div>
        </div>

        ${notifySectionHtml(shipment)}

        <div class="section">
          <div class="section-head">
            <h3>航班明细</h3><span class="count">${(shipment.batches ?? []).length} 条</span>
            <span class="spacer"></span>
          </div>
          ${(shipment.batches ?? []).length
            ? shipment.batches.map(batchCardHtml).join('')
            : '<p class="small muted">还没有查询到航班数据。</p>'}
        </div>

        <div class="section">
          <div class="section-head">
            <h3>航司页面截图</h3><span class="count">${shotList.length} 张</span>
            <span class="spacer"></span>
            <button class="btn btn-sm" type="button" data-action="screenshot-drawer">${icon('image')}截图</button>
          </div>
          <div class="shots" id="shotList">
            ${shotList.length ? shotList.map((shot) => `
              <div class="shot" data-action="view-screenshot" data-id="${esc(shot.id)}">
                <img alt="航司截图" data-shot="${esc(shot.id)}">
                <span class="shot-meta">${esc(F.shortStamp(shot.createdAt))}</span>
              </div>`).join('') : '<p class="small muted">还没有截图。点「截图」会查一次并保存航司页面（后端查不到的航司由插件截）。</p>'}
          </div>
        </div>
      </div>
      <footer class="drawer-actions">
        <button class="btn btn-primary btn-sm" type="button" data-action="refresh-drawer">${icon('refresh')}后端查询</button>
        <button class="btn btn-sm" type="button" data-action="local-query-drawer">${icon('globe')}插件查询</button>
        <button class="btn btn-sm" type="button" data-action="copy-awb">${icon('copy')}复制提单号</button>
        <button class="btn btn-sm" type="button" data-action="toggle-drawer">${shipment.enabled ? `${icon('pause')}暂停跟踪` : `${icon('play')}恢复跟踪`}</button>
        ${source ? `<a class="btn btn-sm" href="${esc(source)}" target="_blank" rel="noreferrer">${icon('external')}航司页面</a>` : ''}
        <span class="spacer"></span>
        <button class="btn btn-sm btn-danger" type="button" data-action="delete-drawer">${icon('trash')}删除</button>
      </footer>
    </aside>
  `;
}

async function renderDrawer(awb, { keepScroll = false } = {}) {
  const root = document.getElementById('drawerRoot');
  if (!awb) {
    root.replaceChildren();
    state.drawerAWB = null;
    return;
  }
  const raw = await runBackend((config) => backend.get(config, awb));
  const shipment = mapShipment(raw);
  if (!shipment) {
    root.replaceChildren();
    state.drawerAWB = null;
    return;
  }
  const scroll = keepScroll ? (root.querySelector('.drawer-body')?.scrollTop ?? 0) : 0;
  root.innerHTML = drawerHtml(shipment);
  root.querySelector('.drawer-body').scrollTop = scroll;
  await hydrateScreenshots();
}

async function hydrateScreenshots() {
  const images = document.querySelectorAll('#shotList img[data-shot]');
  for (const image of images) {
    const id = image.dataset.shot;
    try {
      const response = await runBackend((config) => backend.screenshotBytes(config, id));
      const blob = await response.blob();
      image.src = URL.createObjectURL(blob);
    } catch {
      /* 截图可能已被清理 */
    }
  }
}

export async function openDetail(awb) {
  state.drawerAWB = awb;
  await renderDrawer(awb);
}

// ---------------------------------------------------------------------------
// 查询：后端 / 插件（按行触发）
// ---------------------------------------------------------------------------

async function refreshShipment(awb) {
  await runBackend((config) => backend.refreshOne(config, awb));
  return { mode: 'backend' };
}

/** 插件查询：在浏览器里打开航司页面查询并回传后端。 */
async function localQuery(awb) {
  if (state.pendingLocal.has(awb)) {
    toast('该提单正在查询中，请稍候', 'warn');
    return;
  }
  // 后端正在查同一票时不再重复发起
  try {
    const current = mapShipment(await runBackend((config) => backend.get(config, awb)));
    if (current?.checking) {
      toast('后端正在查询该提单，请稍候', 'warn');
      return;
    }
  } catch {
    /* 不在跟踪表里也允许插件查询 */
  }

  state.pendingLocal.add(awb);
  toast(`正在用浏览器查询 ${awb}…`, 'info', 3000);
  try {
    const result = await call('local/query', { awb }, { timeout: 600000 });
    if (!result?.ok) throw new Error(result?.error || '插件查询失败');
    toast(`插件查询完成：${awb}`, 'ok');
    await refresh({ silent: true });
    return result;
  } finally {
    state.pendingLocal.delete(awb);
  }
}

async function waitForUpdate(awb, previousCheckedAt, timeoutMs = 120000) {
  const started = Date.now();
  for (;;) {
    await new Promise((resolve) => setTimeout(resolve, 1500));
    const raw = await runBackend((config) => backend.get(config, awb));
    const shipment = mapShipment(raw);
    if (!shipment) return null;
    if (!previousCheckedAt || shipment.lastCheckedAt !== previousCheckedAt || shipment.checking) {
      return shipment;
    }
    if (Date.now() - started > timeoutMs) return shipment;
  }
}

// ---------------------------------------------------------------------------
// 导出
// ---------------------------------------------------------------------------

async function exportExcel() {
  const { blob, filename } = await runBackend((config) => backend.exportWorkbook(config, state.filter));
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = filename;
  document.body.appendChild(link);
  link.click();
  link.remove();
  setTimeout(() => URL.revokeObjectURL(url), 4000);
  toast('导出已开始下载', 'ok');
}

// ---------------------------------------------------------------------------
// 动作
// ---------------------------------------------------------------------------

registerActions({
  'open-add': async () => openAddDialog(),
  'open-import': async () => openImportDialog(),
  'export-excel': async () => exportExcel(),

  'set-filter': async (element) => {
    state.filter.status = element.dataset.filter;
    state.filter.page = 1;
    await loadList();
  },

  'reset-filter': async () => {
    state.filter = { ...state.filter, query: '', status: 'all', page: 1 };
    const input = document.getElementById('searchInput');
    if (input) input.value = '';
    await loadList();
  },

  search: (element) => {
    state.filter.query = element.value.trim();
    state.filter.page = 1;
    clearTimeout(element.__timer);
    element.__timer = setTimeout(() => { void loadList({ silent: true }); }, 220);
  },

  sort: async (element) => {
    state.filter.sort = element.value;
    state.filter.page = 1;
    await loadList();
  },

  'page-size': async (element) => {
    state.filter.pageSize = Number(element.value) || 20;
    state.filter.page = 1;
    await loadList();
  },

  'go-page': async (element) => {
    state.filter.page = Number(element.dataset.page) || 1;
    await loadList();
    document.querySelector('.content')?.scrollTo({ top: 0, behavior: 'smooth' });
  },

  'open-detail': async (element) => {
    const awb = element.dataset.awb;
    if (awb) await openDetail(awb);
  },

  'toggle-select': async (element, event) => {
    event.stopPropagation();
    const awb = element.dataset.awb;
    if (element.checked) state.selection.add(awb);
    else state.selection.delete(awb);
    element.closest('tr')?.classList.toggle('is-checked', element.checked);
    document.getElementById('bulkBar').innerHTML = bulkBarHtml();
  },

  'toggle-select-all': async (element, event) => {
    event.stopPropagation();
    const items = state.list?.items ?? [];
    if (element.checked) items.forEach((item) => state.selection.add(item.awb));
    else items.forEach((item) => state.selection.delete(item.awb));
    renderList();
  },

  'clear-selection': async () => {
    state.selection.clear();
    renderList();
  },

  'refresh-selected': async () => {
    const awbs = [...state.selection];
    if (!awbs.length) return;
    const result = await runBackend((config) => backend.refresh(config, awbs));
    toast(result?.queued ? `后端已排队 ${result.queued} 条` : '后端没有可刷新的提单', 'ok');
    setTimeout(() => { void refresh({ silent: true }); }, 1500);
  },

  'delete-selected': async () => {
    const awbs = [...state.selection];
    if (!awbs.length) return;
    const confirmed = await confirmDialog({
      title: '删除所选提单',
      message: `确定要从后端跟踪表删除这 ${awbs.length} 条吗？截图与通知记录会一并清理，且不可恢复。`,
      confirmText: '删除',
      danger: true,
    });
    if (!confirmed) return;
    await runBackend((config) => backend.removeMany(config, awbs));
    state.selection.clear();
    await refresh();
    toast('已删除', 'ok');
  },

  'refresh-one': async (element) => {
    const awb = element.dataset.awb;
    const previous = await runBackend((config) => backend.get(config, awb)).catch(() => null);
    toast(`正在查询 ${awb}…`, 'info', 2500);
    const outcome = await refreshShipment(awb);
    if (outcome.mode === 'backend') {
      await waitForUpdate(awb, mapShipment(previous)?.lastCheckedAt ?? null);
    }
    await refresh({ silent: true });
    toast('查询已完成', 'ok');
  },

  'toggle-shipment': async (element) => {
    const awb = element.dataset.awb;
    const shipment = state.list?.items.find((item) => item.awb === awb);
    const enabled = !(shipment?.enabled ?? true);
    await runBackend((config) => backend.patch(config, awb, { enabled }));
    await refresh({ silent: true });
    toast(enabled ? '已恢复跟踪' : '已暂停跟踪', 'ok');
  },

  'delete-one': async (element) => {
    const awb = element.dataset.awb;
    const confirmed = await confirmDialog({
      title: '删除跟踪',
      message: `确定不再跟踪 ${awb} 吗？`,
      confirmText: '删除',
      danger: true,
    });
    if (!confirmed) return;
    await runBackend((config) => backend.remove(config, awb));
    if (state.drawerAWB === awb) await renderDrawer(null);
    await refresh();
    toast('已删除', 'ok');
  },

  'close-drawer': async () => {
    state.drawerAWB = null;
    document.getElementById('drawerRoot').replaceChildren();
  },

  'refresh-drawer': async () => {
    const awb = state.drawerAWB;
    if (!awb) return;
    const previous = await runBackend((config) => backend.get(config, awb)).catch(() => null);
    const outcome = await refreshShipment(awb);
    if (outcome.mode === 'backend') {
      await waitForUpdate(awb, mapShipment(previous)?.lastCheckedAt ?? null);
    }
    await renderDrawer(awb, { keepScroll: true });
    await refresh({ silent: true });
  },

  'screenshot-drawer': async () => {
    const awb = state.drawerAWB;
    if (!awb) return;
    const prefixes = state.pluginSettings?.skipPrefixes ?? [];
    const pluginManaged = prefixes.includes(String(awb).slice(0, 3));
    if (pluginManaged) {
      toast('该航司由插件截图，正在查询并截图…', 'info', 4000);
      await localQuery(awb);
    } else {
      toast('正在截取航司页面…', 'info', 5000);
      try {
        await runBackend((config) => backend.screenshot(config, awb));
      } catch {
        toast('后端截图失败，改用插件查询并截图…', 'warn', 4000);
        await localQuery(awb);
      }
    }
    toast('截图已保存', 'ok');
    await renderDrawer(awb, { keepScroll: true });
  },

  // 列表操作栏：插件查询（在浏览器里打开航司页面）
  // 列表/详情：手动（重新）发送企微通知
  'notify-now': async (element) => {
    const awb = element.dataset.awb;
    const event = element.dataset.event || 'split';
    if (!awb) return;
    const result = await runBackend((config) => backend.notify(config, awb, event));
    if (result?.queued) {
      toast(result.screenshot_id
        ? `已加入通知队列（带最新截图）`
        : '已加入通知队列（暂无截图，将用数据快照）', 'ok', 4000);
    } else {
      toast('没有启用的群机器人订阅该事件，未发送', 'warn', 4000);
    }
    setTimeout(() => {
      void refresh({ silent: true });
      if (state.drawerAWB === awb) void renderDrawer(awb, { keepScroll: true });
    }, 4000);
  },

  'local-query': async (element) => {
    const awb = element.dataset.awb;
    if (!awb) return;
    element.closest('tr')?.classList.add('is-checking');
    try {
      await localQuery(awb);
    } finally {
      element.closest('tr')?.classList.remove('is-checking');
    }
  },

  'local-query-drawer': async () => {
    const awb = state.drawerAWB;
    if (!awb) return;
    await localQuery(awb);
    await renderDrawer(awb, { keepScroll: true });
  },

  'toggle-drawer': async () => {
    const awb = state.drawerAWB;
    if (!awb) return;
    const raw = await runBackend((config) => backend.get(config, awb));
    const shipment = mapShipment(raw);
    await runBackend((config) => backend.patch(config, awb, { enabled: !shipment.enabled }));
    await renderDrawer(awb, { keepScroll: true });
    await refresh({ silent: true });
  },

  'copy-awb': async () => {
    if (state.drawerAWB) {
      await navigator.clipboard.writeText(state.drawerAWB);
      toast('已复制提单号', 'ok');
    }
  },

  'delete-drawer': async () => {
    const awb = state.drawerAWB;
    if (!awb) return;
    const confirmed = await confirmDialog({
      title: '删除跟踪',
      message: `确定不再跟踪 ${awb} 吗？`,
      confirmText: '删除',
      danger: true,
    });
    if (!confirmed) return;
    await runBackend((config) => backend.remove(config, awb));
    await renderDrawer(null);
    await refresh();
    toast('已删除', 'ok');
  },

  'view-screenshot': async (element) => {
    const id = element.dataset.id;
    try {
      const response = await runBackend((config) => backend.screenshotBytes(config, id));
      const blob = await response.blob();
      const url = URL.createObjectURL(blob);
      openModal({
        title: `航司截图 · ${state.drawerAWB ?? ''}`,
        subtitle: `${Math.round(blob.size / 1024)} KB`,
        wide: true,
        body: `<div style="text-align:center"><img src="${url}" alt="航司页面截图"
                style="max-width:100%;border-radius:8px;border:1px solid var(--border)"></div>`,
        footer: '<button class="btn" type="button" data-modal-close>关闭</button>',
      });
    } catch (error) {
      toast(error.message, 'danger');
    }
  },
});