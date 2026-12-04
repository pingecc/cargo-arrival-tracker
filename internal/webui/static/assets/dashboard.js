// 工作台页：KPI、搜索/筛选、跟踪列表、分页、详情抽屉、新增/导入面板。

import {
  $, $$, action, app, api, bannerHtml, closeContextMenu, confirmDialog, contextMenu,
  copyText, esc, icon, openExternal, setBusyButton, setBanner, state, tag, toast,
} from './core.js'
import {
  batchTitle, clampPage, downloadFileName, FILTERS, filterLabel, formatBytes,
  kind, kindTone, notificationLine, pageCount, pagerSummary, parseAWBs, pieces,
  splitMail, statusTone, text, timeNow, visiblePages,
} from './format.js'

const COLUMNS = [
  { key: 'check', title: '', width: 38 },
  { key: 'awb', title: '提单号', width: 142 },
  { key: 'airline', title: '航司', width: 150 },
  { key: 'status', title: '状态', width: 130 },
  { key: 'batch', title: '分批', width: 70 },
  { key: 'pieces', title: '件数', width: 68, numeric: true },
  { key: 'arrival', title: '最新落地', width: 140 },
  { key: 'kind', title: '类型', width: 66 },
  { key: 'last_checked', title: '最后查询', width: 130 },
  { key: 'error', title: '结果', width: 84 },
  { key: 'note', title: '备注', width: 130 },
]

let importSeq = 0

function kpiHtml({ filter, label, hint, value, iconName, tone = 'blue', clickable = true }) {
  const active = state.filter === filter
  const number = Number(value) || 0
  const inner = `
    <span class="kpi-ico ${tone}">${icon(iconName)}</span>
    <span class="kpi-text"><span class="kpi-label">${esc(label)}</span><strong class="kpi-value">${number}</strong></span>`
  if (!clickable) {
    return `<div class="kpi" title="${esc(hint)}" data-kpi="${esc(filter)}">${inner}</div>`
  }
  return `<button type="button" class="kpi${active ? ' active' : ''}" data-action="kpi-filter"
    data-filter="${esc(filter)}" data-kpi="${esc(filter)}" title="${esc(hint)}"
    aria-pressed="${active}">${inner}</button>`
}

function chipsHtml() {
  return FILTERS
    .map(([id, label]) => `<button type="button" class="chip${state.filter === id ? ' active' : ''}"
      data-action="filter" data-filter="${id}" aria-pressed="${state.filter === id}">${label}</button>`)
    .join('')
}

function tableHeadHtml() {
  return `<thead><tr>${COLUMNS.map((column) => {
    if (column.key === 'check') {
      return `<th class="col-check" style="width:${column.width}px">
        <input type="checkbox" class="row-check" id="check-all" data-action="toggle-all"
          aria-label="全选本页提单" title="全选本页提单">
      </th>`
    }
    return `<th${column.numeric ? ' class="num"' : ''} style="width:${column.width}px">${column.title}</th>`
  }).join('')}</tr></thead>`
}

function addPanelHtml() {
  return `<section class="card add-panel" id="add-panel">
    <div class="card-head">
      <div class="card-titles">
        <h2>新增跟踪提单</h2>
        <p>手工输入或从 Excel/CSV 导入；加入后由后端按计划查询航司状态</p>
      </div>
      <div class="card-actions">
        <button type="button" class="btn btn-secondary btn-sm" data-action="open-import">${icon('upload')}从 Excel 导入</button>
        <button type="button" class="btn btn-ghost btn-sm" data-action="close-add">关闭</button>
      </div>
    </div>
    <div class="card-body">
      <textarea class="textarea" id="add-text" placeholder="888-12345678&#10;777-87654321"
        aria-label="提单号，一行一个">${esc(state.addText)}</textarea>
      <input class="input" id="add-note" maxlength="500" value="${esc(state.addNote)}"
        placeholder="备注（可选，最多 500 字）" aria-label="备注">
      <div class="form-row">
        <button type="button" class="btn btn-primary btn-sm" data-action="add-submit" id="add-submit">加入跟踪</button>
        <button type="button" class="btn btn-ghost btn-sm" data-action="close-add">取消</button>
        <span class="muted small" id="add-info">${esc(state.addInfo)}</span>
      </div>
      <div class="import-info" id="import-info">${esc(state.importInfo)}</div>
      <div id="import-preview"></div>
      <input type="file" id="import-file" class="hidden" accept=".xlsx,.xlsm,.csv,.txt" aria-hidden="true" tabindex="-1">
    </div>
  </section>`
}

function importPreviewHtml() {
  if (!state.importItems.length) return ''
  const shown = state.importItems.slice(0, 12)
  return `<div class="import-preview">
    <strong>解析到 ${state.importItems.length} 个提单号，确认后一起加入跟踪：</strong>
    ${shown.map((item) => `<span class="preview-line">${esc(item)}</span>`).join('')}
    ${state.importItems.length > shown.length ? `<span class="muted small">…等 ${state.importItems.length} 条</span>` : ''}
    <div class="btn-row">
      <button type="button" class="btn btn-primary btn-sm" data-action="import-confirm" id="import-confirm"
        ${state.importBusy ? 'disabled' : ''}>${icon('check')}${state.importBusy ? '加入中…' : '确认加入跟踪'}</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="import-retry" ${state.importBusy ? 'disabled' : ''}>重新选择</button>
      <button type="button" class="btn btn-ghost btn-sm" data-action="import-clear" ${state.importBusy ? 'disabled' : ''}>清空</button>
    </div>
  </div>`
}

function emptyRowHtml() {
  if (state.busy && !state.lastSync) {
    return `<tr class="empty-row"><td colspan="${COLUMNS.length}"><div class="empty-box">
      <div class="loading-box"><span class="spinner spinner-lg" role="status" aria-label="正在读取跟踪列表"></span>
      <span>正在读取跟踪列表…</span></div></div></td></tr>`
  }
  const filtered = state.search !== '' || state.filter !== 'all'
  if (filtered) {
    return `<tr class="empty-row"><td colspan="${COLUMNS.length}"><div class="empty-box">
      <p>没有匹配的提单；换个关键词，或清除筛选后再看。</p>
      <div class="empty-actions"><button type="button" class="btn btn-secondary btn-sm"
        data-action="empty-clear-filter">清除筛选</button></div>
    </div></td></tr>`
  }
  return `<tr class="empty-row"><td colspan="${COLUMNS.length}"><div class="empty-box">
    <p>暂无跟踪提单；可以手工新增，或从 Excel 导入一列提单号。</p>
    <div class="empty-actions">
      <button type="button" class="btn btn-primary btn-sm" data-action="open-add">新增提单</button>
      <button type="button" class="btn btn-secondary btn-sm" data-action="open-import">Excel 导入</button>
    </div>
  </div></td></tr>`
}

function shipmentRowHtml(item) {
  const failed = Boolean(item.last_error)
  const status = text(item.status, '—')
  const statusCell = status === '—'
    ? '<span class="faint">—</span>'
    : tag(status, statusTone(status))
  const batchCell = item.is_split
    ? tag(`${item.batch_count} 批`, 'amber')
    : '<span class="faint">—</span>'
  const arrival = text(item.arrival_time, '—')
  const arrivalKind = text(item.arrival_kind, '')
  // 没有实际落地时间时，这里显示的是预计（再没有才是计划）落地时间；
  // 单元格自带口径提示，避免被当成「已实际落地」。
  const arrivalTone = arrivalKind === '实际' ? 'actual' : 'other'
  const arrivalTitle = arrival === '—'
    ? '航司暂未给出落地时间'
    : arrivalKind === '实际'
      ? '实际落地时间'
      : arrivalKind === '预计'
        ? '实际落地未出，显示预计落地时间'
        : arrivalKind === '计划'
          ? '尚无预计时间，显示计划落地时间'
          : '航司给出落地时间，但未标注口径'
  const arrivalCell = arrival === '—'
    ? `<span class="faint" title="${esc(arrivalTitle)}">—</span>`
    : `<span class="arrival ${arrivalTone}" title="${esc(arrivalTitle)}">${
      arrivalKind === '实际' || arrivalKind === ''
        ? ''
        : `<em class="arrival-hint">${esc(arrivalKind)}</em>`
    }${esc(arrival)}</span>`
  const kindValue = kind(item.arrival_kind)
  const kindCell = kindValue === '—'
    ? '<span class="faint">—</span>'
    : tag(kindValue, kindTone(kindValue))
  const note = text(item.note, '')
  const stopReason = text(item.stop_reason, '')
  const noteText = note || (stopReason ? '自动停止' : '—')
  const noteTitle = note || stopReason || ''
  const resultCell = failed ? tag('异常', 'red') : tag('正常', 'green')
  const selected = state.selected === item.awb ? ' selected' : ''
  const checked = state.checked.has(item.awb)

  return `<tr data-action="open-detail" data-awb="${esc(item.awb)}" tabindex="0"
      class="${selected.trim()}${checked ? ' is-checked' : ''}" aria-label="提单 ${esc(item.awb)}">
    <td class="col-check">
      <input type="checkbox" class="row-check" data-action="toggle-check" data-awb="${esc(item.awb)}"
        aria-label="选择提单 ${esc(item.awb)}"${checked ? ' checked' : ''}>
    </td>
    <td><span class="awb-cell"><span class="awb" data-action="copy-awb" data-awb="${esc(item.awb)}"
        title="点击复制提单号 ${esc(item.awb)}" role="button" tabindex="-1">${esc(item.awb)}</span>
      ${failed ? '<span class="err-dot" title="最近一次查询失败"></span>' : ''}</span></td>
    <td title="${esc(text(item.airline_name, ''))}">${esc(text(item.airline_name, '—'))}</td>
    <td title="${esc(text(item.status, ''))}">${statusCell}</td>
    <td>${batchCell}</td>
    <td class="num"><span class="mono">${esc(pieces(item.pieces))}</span></td>
    <td>${arrivalCell}</td>
    <td>${kindCell}</td>
    <td class="cell-muted" title="${esc(text(item.last_checked_at, ''))}">${esc(text(item.last_checked_at, '—'))}</td>
    <td title="${esc(text(item.last_error, ''))}">${resultCell}</td>
    <td class="cell-muted" title="${esc(noteTitle)}">${esc(noteText)}</td>
  </tr>`
}

function pageSizeChipsHtml() {
  return [20, 50, 100]
    .map((size) => `<button type="button" class="chip sm${state.pageSize === size ? ' active' : ''}"
      data-action="page-size" data-size="${size}" aria-pressed="${state.pageSize === size}">${size}</button>`)
    .join('')
}

function paginationHtml() {
  const pages = pageCount(state.total, state.pageSize)
  const current = clampPage(state.pageNo, state.total, state.pageSize)
  const buttons = visiblePages(current, pages).map((page) => `<button type="button"
    class="page-btn${page === current ? ' active' : ''}" data-action="go-page" data-page="${page}"
    aria-label="第 ${page} 页"${page === current ? ' aria-current="page"' : ''}>${page}</button>`).join('')
  return `<div class="pagination" aria-label="跟踪列表分页">
    <button type="button" class="page-btn" data-action="go-page" data-page="${current - 1}"
      aria-label="上一页"${current <= 1 ? ' disabled' : ''}>${icon('left')}</button>
    ${buttons}
    <button type="button" class="page-btn" data-action="go-page" data-page="${current + 1}"
      aria-label="下一页"${current >= pages ? ' disabled' : ''}>${icon('right')}</button>
  </div>`
}

function renderTable(focusAWB = '') {
  const body = $('#shipment-body')
  if (!body) return
  body.innerHTML = state.shipments.length ? state.shipments.map(shipmentRowHtml).join('') : emptyRowHtml()
  syncSelection()
  if (focusAWB) {
    const node = $(`#shipment-body input[data-awb="${focusAWB}"]`)
    if (node) node.focus()
  }
}

/** 已勾选且仍在当前页的提单号（清除时以它为准）。 */
function selectedAWBs() {
  const visible = new Set(state.shipments.map((item) => item.awb))
  return Array.from(state.checked).filter((awb) => visible.has(awb))
}

/**
 * 同步勾选相关 UI：行内复选框、表头全选（含半选）、卡片上的「清除所选」
 * 以及筛选栏里的「已选 N 条」。任何会改变 state.checked 的操作后都要调用。
 */
function syncSelection() {
  const count = selectedAWBs().length
  const inline = $('#selection-inline')
  if (inline) {
    inline.hidden = count === 0
    const label = $('#selection-count')
    if (label) label.textContent = String(count)
  }
  const remove = $('#delete-selected')
  if (remove) remove.disabled = count === 0

  const all = $('#check-all')
  if (all) {
    const total = state.shipments.length
    all.disabled = total === 0
    all.checked = total > 0 && count === total
    all.indeterminate = count > 0 && count < total
  }
  for (const input of $$('#shipment-body input[data-awb]')) {
    input.checked = state.checked.has(input.dataset.awb)
  }
}

/** 清空勾选（切换分页/筛选/搜索、清除成功后调用）。 */
function resetSelection() {
  if (!state.checked.size) return
  state.checked.clear()
  syncSelection()
}

/** 自动刷新后把已经不存在的提单从勾选里剔除，避免清除到看不见的行。 */
function pruneSelection() {
  const visible = new Set(state.shipments.map((item) => item.awb))
  let changed = false
  for (const awb of Array.from(state.checked)) {
    if (!visible.has(awb)) {
      state.checked.delete(awb)
      changed = true
    }
  }
  if (changed) syncSelection()
}

function toggleCheck(element) {
  const awb = element?.dataset?.awb
  if (!awb) return
  // 复选框的勾选由浏览器完成，这里只按它的最终状态同步 state。
  if (element.checked) state.checked.add(awb)
  else state.checked.delete(awb)
  renderTable(awb)
}

function toggleAll(element) {
  // 表头复选框（含半选）点击后的目标状态就是「全选 / 全不选」。
  if (element?.checked) state.shipments.forEach((item) => state.checked.add(item.awb))
  else state.checked.clear()
  renderTable()
}

function renderPager() {
  const summary = $('#pager-summary')
  if (summary) summary.textContent = pagerSummary(state.total, state.pageNo, state.pageSize, state.shipments.length)
  const sizes = $('#page-sizes')
  if (sizes) sizes.innerHTML = pageSizeChipsHtml()
  const host = $('#pagination')
  if (host) host.innerHTML = paginationHtml()
}

function syncKpi() {
  const counts = state.summary.counts || {}
  for (const [key, value] of Object.entries({
    all: counts.total,
    active: counts.active,
    today: counts.today_landed,
    split: counts.split,
    error: counts.error,
    paused: counts.paused,
  })) {
    const node = document.querySelector(`[data-kpi="${key}"] .kpi-value`)
    if (node) node.textContent = String(Number(value) || 0)
  }
  for (const node of $$('.kpi[data-filter]')) {
    const active = node.dataset.filter === state.filter
    node.classList.toggle('active', active)
    node.setAttribute('aria-pressed', String(active))
  }
}

function syncFilterChips() {
  for (const node of $$('.chip[data-action="filter"]')) {
    const active = node.dataset.filter === state.filter
    node.classList.toggle('active', active)
    node.setAttribute('aria-pressed', String(active))
  }
}

function syncSearch() {
  const input = $('#search-input')
  if (input) input.value = state.search
  const clear = $('#search-clear')
  if (clear) clear.hidden = state.search === ''
}

function focusAddText() {
  requestAnimationFrame(() => {
    const node = $('#add-text')
    if (node) {
      node.focus()
      node.setSelectionRange(node.value.length, node.value.length)
    }
  })
}

function renderAddPanel() {
  const slot = $('#add-panel-slot')
  const page = $('.page-dashboard')
  if (!slot || !page) return
  slot.innerHTML = state.showAdd ? addPanelHtml() : ''
  page.classList.toggle('has-add', state.showAdd)
  if (state.showAdd) {
    const textarea = $('#add-text')
    const note = $('#add-note')
    if (textarea) textarea.addEventListener('input', () => { state.addText = textarea.value })
    if (note) note.addEventListener('input', () => { state.addNote = note.value })
    const file = $('#import-file')
    if (file) file.addEventListener('change', () => handlePickedFile(file))
    renderImportPreview()
  }
}

function renderImportPreview() {
  const info = $('#import-info')
  if (info) info.textContent = state.importInfo
  const preview = $('#import-preview')
  if (preview) preview.innerHTML = importPreviewHtml()
}

function openAdd() {
  if (!state.showAdd) {
    state.showAdd = true
    renderAddPanel()
  }
  focusAddText()
}

function closeAdd() {
  importSeq += 1
  state.showAdd = false
  state.importItems = []
  state.importInfo = ''
  state.importBusy = false
  renderAddPanel()
}

async function handlePickedFile(input) {
  const file = input.files && input.files[0]
  input.value = ''
  if (!file) return
  if (file.size > 20 * 1024 * 1024) {
    state.importInfo = '文件超过 20MB，请先拆分'
    renderImportPreview()
    return
  }
  const seq = ++importSeq
  state.importInfo = `正在解析 ${file.name}…`
  state.importItems = []
  renderImportPreview()
  try {
    const result = await api.importFile(file)
    if (seq !== importSeq) return
    state.importItems = result.awbs || []
    const column = result.column || '自动识别'
    state.importInfo = `解析成功：${result.count || state.importItems.length} 个提单号（来源列：${column}，共 ${result.total_rows || 0} 行），确认后加入跟踪`
    renderImportPreview()
  } catch (error) {
    if (seq !== importSeq) return
    state.importInfo = `解析失败：${error.message}`
    renderImportPreview()
  }
}

function openImport() {
  openAdd()
  state.importInfo = ''
  renderImportPreview()
  requestAnimationFrame(() => {
    const input = $('#import-file')
    if (input) input.click()
  })
}

/* ------------------------------------------------------------------ 加载 */

export async function load({ silent = false } = {}) {
  if (!state.connected) return
  if (state.busy) return
  state.busy = true
  app.renderShell()
  if (!silent) renderTable()
  try {
    const [list, summary] = await Promise.allSettled([
      api.listShipments({
        q: state.search,
        filter: state.filter,
        sort: state.sort,
        page: state.pageNo,
        pageSize: state.pageSize,
      }),
      api.summary(),
    ])
    if (list.status === 'rejected') throw list.reason
    const data = list.value || {}
    state.shipments = Array.isArray(data.items) ? data.items : []
    state.total = Number(data.total) || 0
    if (summary.status === 'fulfilled' && summary.value) state.summary = summary.value
    state.lastSync = timeNow()

    const pages = pageCount(state.total, state.pageSize)
    if (state.pageNo > pages) {
      state.pageNo = pages
      state.busy = false
      app.renderShell()
      renderTable()
      await load({ silent })
      return
    }
    if (state.selected && !state.shipments.some((item) => item.awb === state.selected)) closeDetail()
  } catch (error) {
    setBanner(`读取工作台失败：${error.message}`, true)
  } finally {
    state.busy = false
    app.renderShell()
    syncKpi()
    syncFilterChips()
    pruneSelection()
    renderTable()
    renderPager()
  }
}

export async function refresh() {
  if (state.busy) return
  await load()
  if (state.selected) loadDetail(state.selected, { reset: false })
}

function applyFilter(id) {
  state.filter = id || 'all'
  state.pageNo = 1
  resetSelection()
  closeDetail()
  syncKpi()
  syncFilterChips()
  renderPager()
  load()
}

function runSearch() {
  const input = $('#search-input')
  if (input) state.search = input.value.trim()
  state.pageNo = 1
  resetSelection()
  closeDetail()
  syncSearch()
  renderPager()
  load()
}

function clearSearch() {
  state.search = ''
  syncSearch()
  runSearch()
}

function goToPage(page) {
  const pages = pageCount(state.total, state.pageSize)
  const next = Math.min(Math.max(1, Number(page) || 1), pages)
  if (next === state.pageNo) return
  state.pageNo = next
  resetSelection()
  closeDetail()
  renderPager()
  load()
}

function setPageSize(size) {
  const next = Math.min(Math.max(1, Number(size) || 20), 200)
  if (next === state.pageSize) return
  state.pageSize = next
  state.pageNo = 1
  resetSelection()
  closeDetail()
  renderPager()
  load()
}

/* ------------------------------------------------------------------ 新增/导入 */

async function addShipments(button) {
  const awbs = parseAWBs(state.addText)
  if (!awbs.length) {
    state.addInfo = '请输入至少一个提单号'
    const info = $('#add-info')
    if (info) info.textContent = state.addInfo
    return
  }
  state.addBusy = true
  state.addInfo = '正在加入跟踪…'
  const info = $('#add-info')
  if (info) info.textContent = state.addInfo
  setBusyButton(button, true, '加入中…')
  try {
    const result = await api.addShipments(awbs, state.addNote.trim())
    state.addInfo = `新增 ${result.added?.length || 0} 条，已存在 ${result.existing?.length || 0} 条，无效 ${result.invalid?.length || 0} 条，已排队 ${result.queued || 0} 条`
    toast({
      type: 'success',
      title: `已加入 ${result.added?.length || 0} 条跟踪`,
      desc: `已存在 ${result.existing?.length || 0} 条，无效 ${result.invalid?.length || 0} 条`,
      duration: 3000,
    })
    state.addText = ''
    state.addNote = ''
    state.addInfo = ''
    closeAdd()
    await load()
  } catch (error) {
    state.addInfo = `新增失败：${error.message}`
    if (info) info.textContent = state.addInfo
    toast({ type: 'error', title: '加入跟踪失败', desc: error.message, duration: 4000 })
  } finally {
    state.addBusy = false
    setBusyButton(button, false)
  }
}

async function confirmImport(button) {
  if (!state.importItems.length) {
    state.importInfo = '没有可加入的提单号'
    renderImportPreview()
    return
  }
  if (state.importBusy) return
  state.importBusy = true
  state.importInfo = '正在加入跟踪…'
  renderImportPreview()
  try {
    const result = await api.addShipments([...state.importItems], state.addNote.trim())
    state.importInfo = `已加入 ${result.added?.length || 0} 条，已存在 ${result.existing?.length || 0} 条，无效 ${result.invalid?.length || 0} 条，排队 ${result.queued || 0} 条`
    toast({
      type: 'success',
      title: `已加入 ${result.added?.length || 0} 条跟踪`,
      desc: `已存在 ${result.existing?.length || 0} 条，无效 ${result.invalid?.length || 0} 条`,
      duration: 3000,
    })
    state.importItems = []
    state.importInfo = ''
    closeAdd()
    await load()
  } catch (error) {
    state.importInfo = `加入跟踪失败：${error.message}`
    renderImportPreview()
  } finally {
    state.importBusy = false
    if (state.showAdd) renderImportPreview()
  }
}

/* ------------------------------------------------------------------ 导出 */

function saveBlob(blob, filename) {
  const url = URL.createObjectURL(blob)
  const link = document.createElement('a')
  link.href = url
  link.download = filename
  link.rel = 'noopener'
  document.body.append(link)
  link.click()
  link.remove()
  // 下载是异步的，稍后再回收 blob，避免刚点就失效。
  setTimeout(() => URL.revokeObjectURL(url), 5000)
}

/** 按当前搜索关键词 + 筛选条件导出（后端不分页，导出全部命中项）。 */
async function exportList(button) {
  if (state.exportBusy) return
  state.exportBusy = true
  setBusyButton(button, true, '导出中…')
  const keyword = state.search.trim()
  const conditions = []
  if (keyword) conditions.push(`关键词「${keyword}」`)
  if (state.filter !== 'all') conditions.push(`筛选「${filterLabel(state.filter)}」`)
  try {
    const response = await api.exportShipments({ q: keyword, filter: state.filter, sort: state.sort })
    const blob = await response.blob()
    const rows = Number(response.headers.get('X-Export-Rows')) || 0
    saveBlob(blob, downloadFileName(response.headers.get('Content-Disposition')))
    toast({
      type: 'success',
      title: `已导出 ${rows} 条提单`,
      desc: conditions.length ? `范围：${conditions.join(' · ')}` : '范围：全部跟踪提单',
      duration: 3500,
    })
  } catch (error) {
    setBanner(`导出失败：${error.message}`, true)
  } finally {
    state.exportBusy = false
    setBusyButton(button, false)
  }
}

/* ------------------------------------------------------------------ 批量清除 */

async function deleteSelected(button) {
  const awbs = selectedAWBs()
  if (!awbs.length) {
    toast({ type: 'info', title: '请先勾选要清除的提单', duration: 2200 })
    return
  }
  const confirmed = await confirmDialog({
    title: '清除跟踪提单',
    message: `确定清除所选的 ${awbs.length} 条提单？该提单的截图文件、截图记录和通知记录都会一并删除，删除后不可恢复。`,
    confirm: `清除 ${awbs.length} 条`,
    danger: true,
  })
  if (!confirmed) return
  setBusyButton(button, true, '清除中…')
  try {
    const result = await api.deleteShipments(awbs)
    const deleted = result?.deleted?.length || 0
    const missing = result?.missing?.length || 0
    if (awbs.includes(state.selected)) closeDetail()
    state.checked.clear()
    toast({
      type: 'success',
      title: `已清除 ${deleted} 条跟踪`,
      desc: missing ? `${missing} 条已不存在，其余已移除` : '历史通知记录已保留',
      duration: 3200,
    })
    await load()
  } catch (error) {
    setBanner(`清除失败：${error.message}`, true)
  } finally {
    setBusyButton(button, false)
    // setBusyButton 会重新启用按钮，清除后没有勾选时要按选中数量重新禁用。
    syncSelection()
  }
}

/* ------------------------------------------------------------------ 详情抽屉 */

function revokeDetailImage() {
  if (state.detailImage) {
    URL.revokeObjectURL(state.detailImage)
    state.detailImage = ''
  }
}

function drawerHeaderHtml() {
  const shipment = state.detail
  let status = '读取中'
  let tone = 'blue'
  if (shipment) {
    if (shipment.enabled) {
      status = '跟踪中'
      tone = 'green'
    } else {
      status = '已暂停'
      tone = 'amber'
    }
  }
  const sub = shipment
    ? `${text(shipment.airline_name, '未知航司')} · ${text(shipment.status, '暂无状态')}`
    : '正在读取航司数据…'
  return `<div class="drawer-head-row">
    <div class="drawer-title"><span>提单详情</span><h2>${esc(state.selected)}</h2></div>
    ${tag(status, tone)}
    <button type="button" class="btn btn-ghost btn-sm" data-action="detail-copy" title="复制提单号">${icon('copy')}复制</button>
    <button type="button" class="icon-btn" data-action="close-detail" aria-label="关闭详情">${icon('x')}</button>
  </div>
  <div class="drawer-sub">${esc(sub)}</div>`
}

function detailHeroHtml(shipment) {
  const arrival = text(shipment.arrival_time, '—')
  const kindValue = kind(shipment.arrival_kind)
  const hint = kindValue === '实际'
    ? ''
    : kindValue === '预计'
      ? '<span class="shot-hint">实际落地时间未出，这里显示预计落地时间</span>'
      : kindValue === '计划'
        ? '<span class="shot-hint">尚无预计时间，这里显示计划落地时间</span>'
        : ''
  return `<div class="detail-hero">
    <span>最新落地</span>
    <div class="detail-time-row">
      <strong class="detail-time ${kindValue === '实际' ? 'actual' : 'other'}">${esc(arrival)}</strong>
      ${kindValue === '—' ? '' : tag(kindValue, kindTone(kindValue))}
    </div>
    ${hint}
  </div>`
}

function detailGridHtml(shipment) {
  const batch = shipment.is_split ? `${shipment.batch_count} 批` : '否'
  const rows = [
    ['航司', text(shipment.airline_name, '—')],
    ['状态', text(shipment.status, '—')],
    ['件数', pieces(shipment.pieces)],
    ['分批', batch],
    ['最后查询', text(shipment.last_checked_at, '—')],
    ['下次查询', text(shipment.next_check_at, '—')],
    ['轮询间隔', Number(shipment.poll_interval_minutes) > 0 ? `每 ${Number(shipment.poll_interval_minutes)} 分钟` : '—'],
    ['备注', text(shipment.note, '—')],
    ['来源', text(shipment.source, '—')],
  ]
  return `<div class="detail-grid">${rows.map(([label, value]) => `<div class="detail-item">
    <span class="detail-label">${esc(label)}</span><span class="detail-value">${esc(value)}</span>
  </div>`).join('')}</div>`
}

function batchCardHtml(batch, index) {
  const batchKind = kind(batch.arrival_kind)
  // 落地一行带上口径：没有实际落地时这里就是预计（或计划）时间。
  const arrivalLabel = batchKind === '—' ? '落地' : `落地 · ${batchKind}`
  return `<div class="batch-card">
    <div class="batch-head">
      <strong>${esc(batchTitle(batch.batch_label, index))}</strong>
      <span class="spacer"></span>
      ${batchKind === '—' ? '' : tag(batchKind, kindTone(batchKind))}
    </div>
    <span class="batch-meta">${esc(text(batch.origin, '—'))} → ${esc(text(batch.destination, '—'))} · ${esc(text(batch.flight_no, '—'))} · ${esc(pieces(batch.pieces))}</span>
    <span class="batch-line">${esc(arrivalLabel)} ${esc(text(batch.arrival_time, '—'))} · ${esc(text(batch.status, '—'))}</span>
    ${batch.error ? `<span class="batch-error">错误：${esc(batch.error)}</span>` : ''}
  </div>`
}

function screenshotBlockHtml(shipment) {
  if (state.detailImageError) {
    return `<span class="shot-hint">截图加载失败：${esc(state.detailImageError)}</span>`
  }
  if (state.detailImageLoading) {
    return `<div class="loading-box"><span class="spinner"></span><span>正在加载截图…</span></div>`
  }
  if (!state.detailImage) {
    return `<span class="shot-hint">暂无截图。分批通知会自动截图，也可点「截图」手动生成。</span>`
  }
  return `<div class="shot-block">
    <img class="shot-img" src="${esc(state.detailImage)}" alt="航司截图" data-action="preview-image" data-src="${esc(state.detailImage)}">
    <div class="form-row">
      <button type="button" class="btn btn-secondary btn-sm" data-action="preview-image"
        data-src="${esc(state.detailImage)}">${icon('expand')}看大图</button>
      <span class="shot-hint">截图由服务器生成</span>
    </div>
  </div>`
}

function detailBodyHtml() {
  if (!state.detail) {
    if (state.detailLoading) {
      return `<div class="loading-box"><span class="spinner spinner-lg"></span><span>正在读取详情…</span></div>`
    }
    if (state.detailError) {
      return `<span class="batch-error">读取失败：${esc(state.detailError)}</span>
        <div class="form-row"><button type="button" class="btn btn-secondary btn-sm" data-action="detail-retry">重试</button></div>`
    }
    return '<span class="shot-hint">正在读取提单详情…</span>'
  }
  const shipment = state.detail
  const source = text(shipment.source_url, '')
  const children = [
    detailHeroHtml(shipment),
    detailGridHtml(shipment),
    `<div class="detail-actions">
      <button type="button" class="btn btn-primary" data-action="detail-refresh">${icon('refresh')}立即刷新</button>
      <button type="button" class="btn btn-secondary" data-action="detail-shot"
        ${state.shotBusy ? 'disabled' : ''}>${icon('camera')}${state.shotBusy ? '截图中…' : '截图'}</button>
      <button type="button" class="btn btn-secondary" data-action="detail-notify"
        ${state.notifyBusy ? 'disabled' : ''}>${icon('send')}${state.notifyBusy ? '发送中…' : '重新通知'}</button>
      ${shipment.is_split
        ? `<button type="button" class="btn btn-secondary" data-action="detail-mail"
          title="按批次数据生成发给清关行的邮件，可复制">${icon('mail')}清关邮件</button>`
        : ''}
      <button type="button" class="btn btn-ghost" data-action="detail-toggle">${shipment.enabled ? '暂停' : '恢复'}</button>
      <button type="button" class="btn btn-ghost" data-action="detail-delete">删除</button>
    </div>`,
  ]
  if (source) {
    children.push(`<button type="button" class="btn btn-ghost" data-action="detail-source">${icon('external')}打开航司来源</button>`)
  }
  children.push('<span class="section-label">批次明细</span>')
  if (!shipment.batches || !shipment.batches.length) {
    children.push('<span class="shot-hint">还没有批次数据，点「立即刷新」查询航司。</span>')
  } else {
    shipment.batches.forEach((batch, index) => children.push(batchCardHtml(batch, index)))
  }
  children.push('<span class="section-label">航司截图</span>')
  children.push(screenshotBlockHtml(shipment))
  if (shipment.notifications && shipment.notifications.length) {
    children.push('<span class="section-label">最近通知</span>')
    for (const item of shipment.notifications) {
      children.push(`<span class="notify-line${item.status === 'failed' ? ' failed' : ''}">${esc(notificationLine(item))}</span>`)
    }
  }
  return children.join('')
}

function renderDrawer() {
  const root = $('#overlay-root')
  if (!root) return
  if (!state.selected) {
    root.innerHTML = ''
    return
  }
  const oldBody = $('.drawer-body', root)
  const scrollTop = oldBody ? oldBody.scrollTop : 0
  root.innerHTML = `<div class="drawer-layer">
    <div class="drawer-mask" data-action="close-detail"></div>
    <aside class="drawer" role="dialog" aria-modal="true" aria-label="提单详情">
      <header class="drawer-head">${drawerHeaderHtml()}</header>
      <div class="drawer-body">${detailBodyHtml()}</div>
    </aside>
  </div>`
  const body = $('.drawer-body', root)
  if (body) body.scrollTop = scrollTop
}

export function openDetail(awb) {
  if (!awb) return
  // 已经打开同一票且详情在手（或正在读）时不重复请求；读失败后允许重开。
  if (state.selected === awb && $('.drawer') && (state.detail || state.detailLoading)) return
  closeContextMenu()
  if (mailPending !== awb) mailPending = ''
  state.selected = awb
  state.detail = null
  state.detailLoading = true
  state.detailError = ''
  state.shotBusy = false
  state.notifyBusy = false
  revokeDetailImage()
  state.detailImageError = ''
  state.detailImageLoading = false
  const seq = ++state.detailSeq
  renderDrawer()
  return loadDetail(awb, { reset: true, seq })
}

async function loadDetail(awb, { reset = false, seq = null } = {}) {
  const token = seq ?? ++state.detailSeq
  if (reset) {
    state.detail = null
    state.detailLoading = true
    state.detailError = ''
    revokeDetailImage()
    state.detailImageError = ''
    state.detailImageLoading = false
    renderDrawer()
  }
  try {
    const shipment = await api.getShipment(awb)
    if (state.selected !== awb || token !== state.detailSeq) return
    state.detailLoading = false
    state.detailError = ''
    state.detail = shipment
    renderDrawer()
    if (mailPending === awb) {
      mailPending = ''
      openMail()
    }
    if (shipment.screenshots && shipment.screenshots.length) {
      loadScreenshot(shipment.screenshots[0].id, token)
    } else {
      state.detailImageLoading = false
      revokeDetailImage()
      state.detailImageError = ''
      renderDrawer()
    }
  } catch (error) {
    if (state.selected !== awb || token !== state.detailSeq) return
    state.detailLoading = false
    state.detailError = error.message
    if (mailPending === awb) mailPending = ''
    setBanner(`读取提单详情失败：${error.message}`, true)
    renderDrawer()
  }
}

async function loadScreenshot(id, token) {
  state.detailImageLoading = true
  state.detailImageError = ''
  renderDrawer()
  try {
    const response = await api.screenshotBytes(id)
    const blob = await response.blob()
    if (token !== state.detailSeq) return
    revokeDetailImage()
    state.detailImage = URL.createObjectURL(blob)
    state.detailImageLoading = false
    renderDrawer()
  } catch (error) {
    if (token !== state.detailSeq) return
    state.detailImageLoading = false
    state.detailImageError = error.message
    renderDrawer()
  }
}

export function closeDetail() {
  if (!state.selected) return
  state.detailSeq += 1
  state.selected = ''
  state.detail = null
  state.detailLoading = false
  state.detailError = ''
  state.shotBusy = false
  revokeDetailImage()
  state.detailImageError = ''
  state.detailImageLoading = false
  mailPending = ''
  closeMail()
  renderDrawer()
}

/* ------------------------------------------------------------------ 清关邮件 */

// 邮件模板弹窗：按当前提单的批次数据生成中/英文模板，改完复制主题和正文去发信。
let mailLayer = null
let mailLang = 'en'
let mailPending = ''

function mailEsc(event) {
  if (event.key !== 'Escape') return
  event.preventDefault()
  event.stopPropagation()
  closeMail()
}

function closeMail() {
  if (!mailLayer) return
  document.removeEventListener('keydown', mailEsc, true)
  mailLayer.remove()
  mailLayer = null
}

function mailSubtitle(shipment) {
  const count = Number(shipment.batch_count) || (shipment.batches ? shipment.batches.length : 0)
  const parts = [text(shipment.awb, state.selected), text(shipment.airline_name, '未知航司')]
  if (count) parts.push(`${count} 批`)
  return parts.join(' · ')
}

function mailLangChipsHtml() {
  return [['zh', '中文'], ['en', 'English']]
    .map(([id, label]) => `<button type="button" class="chip sm${mailLang === id ? ' active' : ''}"
      data-action="mail-lang" data-lang="${id}" aria-pressed="${mailLang === id}">${label}</button>`)
    .join('')
}

function mailHtml() {
  const shipment = state.detail || {}
  const mail = splitMail(shipment, mailLang)
  return `<div class="modal mail-modal" role="dialog" aria-modal="true" aria-labelledby="mail-title">
    <div class="mail-head">
      <div class="mail-titles">
        <h3 id="mail-title">清关邮件模板</h3>
        <p>${esc(mailSubtitle(shipment))}</p>
      </div>
      <button type="button" class="icon-btn" data-action="mail-close" aria-label="关闭邮件模板">${icon('x')}</button>
    </div>
    <div class="form-row">
      <span class="field-label">语言</span>
      <div class="chips">${mailLangChipsHtml()}</div>
      <span class="mail-hint">切换语言会按当前批次数据重新生成</span>
    </div>
    <label class="field-label" for="mail-subject">邮件主题</label>
    <div class="mail-line">
      <input class="input" id="mail-subject" value="${esc(mail.subject)}" spellcheck="false" aria-label="邮件主题">
      <button type="button" class="btn btn-secondary btn-sm" data-action="mail-copy-subject">${icon('copy')}复制主题</button>
    </div>
    <label class="field-label" for="mail-body">邮件正文</label>
    <textarea class="textarea mail-body" id="mail-body" spellcheck="false"
      aria-label="邮件正文">${esc(mail.body)}</textarea>
    <span class="mail-hint">内容取自这票提单的批次数据；「____」是航司还没给出的信息，可直接在正文里补，改完再复制。</span>
    <div class="modal-actions">
      <button type="button" class="btn btn-ghost" data-action="mail-close">关闭</button>
      <button type="button" class="btn btn-primary" data-action="mail-copy-body">${icon('copy')}复制正文</button>
    </div>
  </div>`
}

function renderMail() {
  if (!mailLayer) return
  mailLayer.innerHTML = mailHtml()
}

function openMail() {
  if (!state.detail) return
  if (!mailLayer) {
    mailLayer = document.createElement('div')
    mailLayer.className = 'modal-layer'
    mailLayer.addEventListener('click', (event) => {
      if (event.target === mailLayer) closeMail()
    })
    document.addEventListener('keydown', mailEsc, true)
    document.body.append(mailLayer)
  }
  renderMail()
  const body = $('#mail-body', mailLayer)
  if (body) {
    body.focus()
    body.setSelectionRange(0, 0)
    body.scrollTop = 0
  }
}

/** 从列表右键菜单打开：详情还没加载时先加载，加载完再把模板弹出来。 */
function openMailFor(awb) {
  if (state.selected === awb && state.detail) {
    openMail()
    return
  }
  mailPending = awb
  openDetail(awb)
}

function copyMailField(selector, label) {
  const node = $(selector, mailLayer || document)
  if (!node) return
  const value = String(node.value || '').trim()
  if (!value) {
    toast({ type: 'info', title: '内容为空，先补全再复制', duration: 2200 })
    return
  }
  copyText(value, label, label === '邮件正文' ? '可直接粘贴到邮件正文' : '可直接粘贴到邮件主题')
}

function shipmentByAWB(awb) {
  return state.shipments.find((item) => item.awb === awb) || null
}

function showRowMenu(item, x, y) {
  const source = text(item.source_url, '')
  contextMenu([
    { label: '复制提单号', action: () => copyText(item.awb, '提单号') },
    { label: '生成清关邮件…', disabled: !item.is_split, action: () => openMailFor(item.awb) },
    { label: '立即刷新', action: () => refreshShipment(item.awb) },
    { label: '打开航司来源', disabled: !source, action: () => openExternal(source) },
    { separator: true },
    item.enabled
      ? { label: '暂停跟踪', action: () => toggleShipment(item.awb, false) }
      : { label: '恢复跟踪', action: () => toggleShipment(item.awb, true) },
    { label: '删除跟踪…', danger: true, action: () => deleteShipment(item.awb) },
  ], x, y)
}

async function refreshShipment(awb) {
  try {
    await api.refreshShipment(awb)
    setBanner('已加入刷新队列，稍后自动更新', false)
    if (state.selected === awb) loadDetail(awb, { reset: false })
  } catch (error) {
    setBanner(`刷新失败：${error.message}`, true)
  }
}

async function runScreenshot(awb) {
  if (state.shotBusy) return
  state.shotBusy = true
  renderDrawer()
  setBanner('正在截取航司页面，最长约 90 秒…', false)
  try {
    const shot = await api.screenshot(awb)
    setBanner(`截图成功（${formatBytes(shot.bytes)}）`, false)
    if (state.selected === awb) await loadDetail(awb, { reset: false })
  } catch (error) {
    setBanner(`截图失败：${error.message}`, true)
  } finally {
    state.shotBusy = false
    if (state.selected === awb) renderDrawer()
  }
}

async function runNotify(awb) {
  if (state.notifyBusy) return
  const confirmed = await confirmDialog({
    title: '重新发送通知',
    message: `确定向企微群重新发送 ${awb} 的分批通知？发送时会自动补一张最新截图。`,
    confirm: '发送',
  })
  if (!confirmed) return
  state.notifyBusy = true
  renderDrawer()
  try {
    const result = await api.notifyNow(awb, 'split')
    toast({
      type: 'success',
      title: result.queued > 0 ? '已加入企微发送队列' : '没有可发送的通知（检查企微机器人是否启用）',
      desc: awb,
      duration: 2500,
    })
    await load({ silent: true })
    if (state.selected === awb) await loadDetail(awb, { reset: false })
  } catch (error) {
    setBanner(`重新通知失败：${error.message}`, true)
  } finally {
    state.notifyBusy = false
    if (state.selected === awb) renderDrawer()
  }
}

async function toggleShipment(awb, enabled) {
  try {
    await api.updateShipment(awb, { enabled })
    toast({
      type: enabled ? 'success' : 'info',
      title: enabled ? '已恢复跟踪' : '已暂停跟踪',
      desc: awb,
      duration: 2200,
    })
    await load()
    if (state.selected === awb) loadDetail(awb, { reset: false })
  } catch (error) {
    setBanner(`修改跟踪状态失败：${error.message}`, true)
  }
}

async function deleteShipment(awb) {
  const confirmed = await confirmDialog({
    title: '删除跟踪',
    message: `确定不再跟踪 ${awb}？该提单的截图文件、截图记录和通知记录都会一并删除，删除后不可恢复。`,
    confirm: '删除',
    danger: true,
  })
  if (!confirmed) return
  try {
    await api.deleteShipment(awb)
    if (state.selected === awb) closeDetail()
    toast({ type: 'success', title: '已删除跟踪', desc: awb, duration: 2500 })
    await load()
  } catch (error) {
    setBanner(`删除失败：${error.message}`, true)
  }
}

async function refreshAll() {
  try {
    await api.refreshAll()
    toast({
      type: 'success',
      title: '已加入刷新队列',
      desc: '所有启用提单都会尽快查询一次',
      duration: 2500,
    })
    await load()
  } catch (error) {
    setBanner(`刷新全部失败：${error.message}`, true)
  }
}

/* ------------------------------------------------------------------ 挂载 */

export function mount(host) {
  host.innerHTML = `<div class="page page-dashboard${state.showAdd ? ' has-add' : ''}">
    <div class="banner-slot">${bannerHtml()}</div>
    <div class="kpi-row">
      ${kpiHtml({ filter: 'all', label: '全部提单', hint: '已加入跟踪的全部提单', value: state.summary.counts.total, iconName: 'layers' })}
      ${kpiHtml({ filter: 'active', label: '在跟提单', hint: '正在跟踪的提单', value: state.summary.counts.active, iconName: 'package', tone: 'dark' })}
      ${kpiHtml({ filter: 'today', label: '今日落地', hint: '今天新增的落地', value: state.summary.counts.today_landed, iconName: 'plane', tone: 'green', clickable: false })}
      ${kpiHtml({ filter: 'split', label: '分批', hint: '多批次运单', value: state.summary.counts.split, iconName: 'split', tone: 'amber' })}
      ${kpiHtml({ filter: 'error', label: '异常', hint: '需要人工处理', value: state.summary.counts.error, iconName: 'alert', tone: 'red' })}
      ${kpiHtml({ filter: 'paused', label: '已暂停', hint: '暂停自动轮询', value: state.summary.counts.paused, iconName: 'pause', tone: 'muted' })}
    </div>
    <div id="add-panel-slot"></div>
    <section class="card tracking-card">
      <div class="card-head">
        <div class="card-titles">
          <h2>跟踪提单</h2>
          <p>后端按计划查询航司网站；点行查看详情，右键更多操作</p>
        </div>
        <div class="card-actions">
          <button type="button" class="btn btn-primary btn-sm" data-action="open-add">${icon('plus')}新增提单</button>
          <button type="button" class="btn btn-secondary btn-sm" data-action="open-import">${icon('upload')}Excel 导入</button>
          <button type="button" class="btn btn-secondary btn-sm" data-action="export-list" id="export-button"
            title="按当前搜索/筛选条件导出全部提单">${icon('download')}导出 Excel</button>
          <button type="button" class="btn btn-danger btn-sm" data-action="delete-selected" id="delete-selected"
            title="清除勾选的跟踪提单" disabled>${icon('trash')}清除所选</button>
          <button type="button" class="icon-btn bordered" data-action="refresh-all" title="刷新全部" aria-label="刷新全部">${icon('refresh')}</button>
        </div>
      </div>
      <div class="filter-bar">
        <div class="filter-top">
          <div class="filter-search">
            <label class="field-label" for="search-input">关键词</label>
            <div class="search-line">
              <input class="input" id="search-input" type="search" autocomplete="off"
                placeholder="提单号 / 备注 / 航司 / 航班号（Ctrl+F）" value="${esc(state.search)}">
              <button type="button" class="btn btn-secondary btn-lg" data-action="run-search">搜索</button>
              <button type="button" class="btn btn-ghost btn-lg" id="search-clear" data-action="clear-search"
                ${state.search ? '' : 'hidden'}>清除</button>
            </div>
          </div>
          <div class="filter-state">
            <span class="field-label">筛选</span>
            <div class="chips">${chipsHtml()}</div>
          </div>
          <span class="spacer"></span>
        </div>
        <div class="filter-hint">
          <span>点行查看详情 · 勾选后可批量清除 · 右键可复制 / 刷新 / 暂停 / 删除</span>
          <span class="spacer"></span>
          <span class="selection-inline" id="selection-inline" hidden><span>已选 <b id="selection-count">0</b> 条</span> <button type="button" class="link-btn" data-action="clear-selection">取消选择</button></span>
        </div>
      </div>
      <div class="table-wrap">
        <table class="dt shipment-table" aria-label="跟踪提单列表">
          ${tableHeadHtml()}
          <tbody id="shipment-body"></tbody>
        </table>
      </div>
      <div class="pager">
        <span class="pager-summary" id="pager-summary"></span>
        <span class="spacer"></span>
        <span class="pager-label">每页</span>
        <div class="chips" id="page-sizes"></div>
        <div id="pagination"></div>
      </div>
    </section>
  </div>`

  renderAddPanel()
  renderTable()
  renderPager()
  syncSearch()

  const search = $('#search-input')
  if (search) {
    search.addEventListener('input', () => {
      state.search = search.value
      const clear = $('#search-clear')
      if (clear) clear.hidden = state.search === ''
    })
    search.addEventListener('keydown', (event) => {
      if (event.key === 'Enter') {
        event.preventDefault()
        runSearch()
      }
    })
  }

  const body = $('#shipment-body')
  if (body) {
    body.addEventListener('contextmenu', (event) => {
      const row = event.target.closest('tr[data-awb]')
      if (!row) return
      event.preventDefault()
      const item = shipmentByAWB(row.dataset.awb)
      if (item) showRowMenu(item, event.clientX, event.clientY)
    })
  }
}

export function unmount() {
  importSeq += 1
  state.checked.clear()
  mailPending = ''
  closeMail()
  closeContextMenu()
}

export function onKey(event) {
  const target = event.target
  if ((event.key === 'Enter' || event.key === ' ') && target?.matches?.('tr[data-action="open-detail"]')) {
    event.preventDefault()
    openDetail(target.dataset.awb)
    return true
  }
  return false
}

/* ------------------------------------------------------------------ 事件 */

action('nav', (element) => app.navigate(element.dataset.page))

action('kpi-filter', (element) => {
  const id = element.dataset.filter
  applyFilter(state.filter === id && id !== 'all' ? 'all' : id)
})

action('filter', (element) => applyFilter(element.dataset.filter))
action('run-search', () => runSearch())
action('clear-search', () => clearSearch())
action('page-size', (element) => setPageSize(element.dataset.size))
action('go-page', (element) => goToPage(element.dataset.page))

action('open-add', () => openAdd())
action('close-add', () => closeAdd())
action('open-import', () => openImport())
action('add-submit', (element) => addShipments(element))
action('import-confirm', (element) => confirmImport(element))
action('import-retry', () => openImport())
action('import-clear', () => {
  state.importItems = []
  state.importInfo = ''
  renderImportPreview()
})
action('refresh-all', () => refreshAll())

action('export-list', (element) => exportList(element))
action('toggle-check', (element) => toggleCheck(element))
action('toggle-all', (element) => toggleAll(element))
action('clear-selection', () => {
  state.checked.clear()
  renderTable()
})
action('delete-selected', (element) => deleteSelected(element))

action('open-detail', (element) => openDetail(element.dataset.awb))
// 列表里点提单号直接复制（不再跳详情；点这一行的其它位置仍然打开详情）
action('copy-awb', (element) => {
  const awbNumber = element.dataset.awb
  if (awbNumber) copyText(awbNumber, '提单号')
})
action('close-detail', () => closeDetail())
action('detail-copy', () => copyText(state.selected, '提单号'))
action('detail-refresh', () => refreshShipment(state.selected))
action('detail-shot', () => runScreenshot(state.selected))
action('detail-notify', () => runNotify(state.selected))
action('detail-mail', () => openMail())
action('mail-lang', (element) => {
  const next = element.dataset.lang === 'zh' ? 'zh' : 'en'
  if (next === mailLang) return
  mailLang = next
  renderMail()
  const body = $('#mail-body', mailLayer)
  if (body) body.focus()
})
action('mail-copy-subject', () => copyMailField('#mail-subject', '邮件主题'))
action('mail-copy-body', () => copyMailField('#mail-body', '邮件正文'))
action('mail-close', () => closeMail())
action('detail-toggle', () => {
  if (state.detail) toggleShipment(state.detail.awb, !state.detail.enabled)
})
action('detail-delete', () => {
  if (state.detail) deleteShipment(state.detail.awb)
})
action('detail-source', () => {
  if (state.detail) openExternal(state.detail.source_url)
})
action('detail-retry', () => {
  if (state.selected) loadDetail(state.selected, { reset: true })
})

action('empty-clear-filter', () => {
  state.search = ''
  state.filter = 'all'
  state.pageNo = 1
  syncSearch()
  syncFilterChips()
  syncKpi()
  closeDetail()
  renderPager()
  load()
})
action('empty-add', () => openAdd())
action('empty-import', () => openImport())