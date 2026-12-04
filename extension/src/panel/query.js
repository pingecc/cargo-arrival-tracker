// 实时查询页：输入一条提单，选择「后端查询」或「插件查询」。
//
//   后端查询 -> POST /api/query（后端用它的规则/浏览器）
//   插件查询 -> 后台开真实标签页查询，再把结果回传给后端
//
// 结果显示与工作台同一口径；没加入跟踪也能看。

import { state, call, runBackend, backend, icon, esc, toast, registerActions, on, emit } from './core.js';
import * as F from './format.js';
import { mapShipment } from './model.js';

let host = null;
let busy = false;
let currentAWB = '';
let result = null;
let progressText = '';
let elapsedTimer = null;
let startedAt = 0;

export function meta() {
  return {
    title: '实时查询',
    subtitle: '后端查不到时，用「插件查询」在浏览器里打开航司页面查一次',
  };
}

export function actions() {
  return `<button class="btn btn-sm" type="button" data-action="open-add">${icon('plus')}<span>新增到工作台</span></button>`;
}

function formHtml() {
  return `
    <div class="query-hero">
      <input class="input" id="queryInput" placeholder="输入提单号，例如 180-65710223"
             autocomplete="off" spellcheck="false" value="${esc(currentAWB)}">
      <div class="query-actions">
        <button class="btn" type="button" data-action="run-query-local" ${busy ? 'disabled' : ''}>
          ${icon('globe')}插件查询
        </button>
        <button class="btn btn-primary" type="button" data-action="run-query" ${busy ? 'disabled' : ''}>
          ${busy ? '<span class="spinner"></span>查询中…' : `${icon('search')}后端查询`}
        </button>
      </div>
    </div>
    <div id="queryProgress"></div>
    <div id="queryResult"></div>
  `;
}

function recordsHtml(records) {
  if (!records?.length) return '';
  return `
    <div class="result-grid">
      ${records.map((record) => `
        <div class="field">
          <span class="field-label">${esc(record.batch_label ? `批次 ${record.batch_label}` : '航班')}</span>
          <span class="field-value mono">${esc(F.mask(record.flight_no, '待定'))}</span>
        </div>
        <div class="field">
          <span class="field-label">航线</span>
          <span class="field-value mono">${esc(F.routeText(record.origin, record.destination))}</span>
        </div>
        <div class="field">
          <span class="field-label">起飞</span>
          <span class="field-value mono">${esc(F.mask(record.departure_time))}</span>
        </div>
        <div class="field">
          <span class="field-label">落地</span>
          <span class="field-value mono">${esc(F.mask(record.arrival_time))}
            ${record.arrival_kind ? `<em class="kind kind-${F.kindTone(record.arrival_kind)}">${esc(record.arrival_kind)}</em>` : ''}
          </span>
        </div>
        <div class="field">
          <span class="field-label">件数</span>
          <span class="field-value">${esc(F.mask(record.pieces))}</span>
        </div>
        <div class="field">
          <span class="field-label">航班状态</span>
          <span class="field-value">${esc(F.mask(record.status))}</span>
        </div>
      `).join('')}
    </div>
  `;
}

function resultHtml(payload) {
  const { awb, airlineCode, records, error, durationMs, mode } = payload;
  const airlineName = payload.airlineName || '未识别航司';
  const modeLabel = mode === 'local' ? '插件查询（浏览器）' : '后端查询';
  if (!payload.ok) {
    return `
      <div class="result-card">
        <div class="result-head">
          <span class="result-awb">${esc(awb)}</span>
          <span class="status status-danger">查询失败</span>
          <span class="small muted">${esc(airlineName)} · ${modeLabel} · ${Math.round((durationMs || 0) / 1000)} 秒</span>
        </div>
        <div class="detail-error" style="margin:10px 0 0">${esc(error || '未知原因')}</div>
        <p class="form-hint" style="margin-top:8px">
          如果是「验证码 / 滑块 / 风控」，会弹出航司页面让你处理；如果是「未配置查询方式」，
          说明这家航司还没做适配，可在设置里看看是否该交给插件。
        </p>
      </div>`;
  }
  return `
    <div class="result-card">
      <div class="result-head">
        <span class="result-awb">${esc(awb)}</span>
        <span class="status status-ok">查询成功</span>
        <span class="small muted">${esc(airlineName)} · ${modeLabel} · ${Math.round((durationMs || 0) / 1000)} 秒 · ${records.length} 条航班</span>
        <span class="spacer"></span>
        <button class="btn btn-sm" type="button" data-action="add-query-result" data-awb="${esc(awb)}">
          ${icon('plus')}加入工作台
        </button>
      </div>
      ${recordsHtml(records)}
    </div>`;
}

function render() {
  if (!host) return;
  host.innerHTML = formHtml();
  const progressHost = host.querySelector('#queryProgress');
  if (busy) {
    const seconds = startedAt ? Math.round((Date.now() - startedAt) / 1000) : 0;
    progressHost.innerHTML = `
      <div class="progress-line">
        <span class="spinner"></span>
        <span>${esc(progressText || '正在查询…')}</span>
        <span class="spacer"></span>
        <span class="small">${seconds} 秒</span>
      </div>`;
  }
  if (result) host.querySelector('#queryResult').innerHTML = resultHtml(result);
  else if (!busy) {
    host.querySelector('#queryResult').innerHTML = `
      <div class="empty">
        <span class="empty-icon">${icon('search')}</span>
        <h3>输入提单号开始查询</h3>
        <p>后端能查的航司几秒钟出结果；需要验证码或滑块的航司会弹出窗口，
           按提示完成后插件自动继续，并把结果回传给后端。</p>
      </div>`;
  }
  host.querySelector('#queryInput')?.focus();
}

async function queryBackend(awb) {
  const started = Date.now();
  const results = await runBackend((config) => backend.query(config, awb));
  const records = (Array.isArray(results) ? results : [])
    .filter((record) => record && record.ok !== false)
    .map((record) => ({
      flight_no: record.flight_no ?? null,
      origin: record.origin ?? null,
      destination: record.destination ?? null,
      pieces: typeof record.pieces === 'number' ? record.pieces : null,
      departure_time: record.departure_time ?? null,
      arrival_time: record.arrival_time ?? null,
      arrival_kind: record.arrival_kind ?? null,
      status: record.status ?? null,
      batch_label: record.batch_label ?? null,
    }));
  const failures = (Array.isArray(results) ? results : []).filter((record) => record && record.ok === false);
  const ok = records.length > 0;
  return {
    ok,
    awb,
    mode: 'backend',
    airlineCode: awb.slice(0, 3),
    airlineName: results?.[0]?.airline_name ?? '',
    records,
    error: ok ? null : (failures[0]?.error || '后端没有查到航班数据'),
    durationMs: Date.now() - started,
  };
}

async function runQuery(mode = 'backend') {
  const input = host?.querySelector('#queryInput');
  const awb = String(input?.value ?? '').trim();
  if (!awb) {
    toast('请先输入提单号', 'warn');
    return;
  }
  if (busy) return;
  busy = true;
  currentAWB = awb;
  result = null;
  progressText = mode === 'local' ? '正在打开航司页面…' : '正在请求后端…';
  startedAt = Date.now();
  render();

  elapsedTimer = setInterval(() => {
    const line = host?.querySelector('.progress-line .small');
    if (line) line.textContent = `${Math.round((Date.now() - startedAt) / 1000)} 秒`;
    const textNode = host?.querySelector('.progress-line span:nth-child(2)');
    if (textNode && progressText) textNode.textContent = progressText;
  }, 1000);

  try {
    if (mode === 'local') {
      const local = await call('local/query', { awb }, { timeout: 420000 });
      result = {
        ok: Boolean(local?.ok),
        awb,
        mode: 'local',
        airlineCode: local?.airline?.code ?? awb.slice(0, 3),
        airlineName: local?.airline?.name ?? '',
        records: local?.records ?? [],
        error: local?.error ?? null,
        durationMs: local?.durationMs ?? (Date.now() - startedAt),
      };
      // 查完顺便把后端的最新状态拉回来（已入库时）
      if (result.ok) {
        try {
          const shipment = mapShipment(await runBackend((config) => backend.get(config, awb)));
          if (shipment?.airlineName) result.airlineName = shipment.airlineName;
        } catch {
          /* 未加入跟踪表时正常 */
        }
      }
    } else {
      result = await queryBackend(awb);
    }
  } catch (error) {
    result = { ok: false, awb, error: error.message, records: [], durationMs: Date.now() - startedAt };
  } finally {
    busy = false;
    clearInterval(elapsedTimer);
    elapsedTimer = null;
    render();
  }
}

export async function mount(target) {
  host = target;
  render();
}

export async function refresh() {
  // 实时查询页不随列表刷新，避免打断输入
}

on('progress', (payload) => {
  if (!busy || !payload || payload.awb !== currentAWB) return;
  progressText = payload.message || progressText;
  const node = host?.querySelector('.progress-line span:nth-child(2)');
  if (node) node.textContent = progressText;
});

registerActions({
  'run-query': async () => { await runQuery('backend'); },
  'run-query-local': async () => { await runQuery('local'); },

  'add-query-result': async (element) => {
    const awb = element.dataset.awb;
    try {
      const raw = await runBackend((config) => backend.add(config, { awbs: [awb], source: 'query' }));
      if (raw?.added?.length) {
        toast('已加入工作台', 'ok');
        emit('data-changed');
      } else {
        toast('这条提单已经在工作台里了', 'warn');
      }
    } catch (error) {
      toast(error.message, 'danger');
    }
  },
});