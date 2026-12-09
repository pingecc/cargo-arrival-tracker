// 工作台页：KPI、搜索/筛选、跟踪列表、分页、详情抽屉、新增/导入面板。

import {
  $, $$, action, app, api, bannerHtml, closeContextMenu, confirmDialog, contextMenu,
  copyText, esc, icon, openExternal, saveBlob, setBusyButton, setBanner, state, tag, toast,
} from './core.js'
import {
  batchTitle, clampPage, downloadFileName, FILTERS, filterLabel, formatBytes,
  kind, kindTone, notificationLine, pageCount, pagerSummary, parseAWBs, pieces,
  resultMeta, splitMail, text, timeNow, visiblePages,
} from './format.js'
import { LIST_COLUMNS, listCellsHtml, listHeadCellsHtml } from './listview.js'

/** 勾选列宽度（只有工作台有）。 */
const CHECK_COLUMN_WIDTH = 38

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

// 筛选提示：选中「异常 / 暂无数据」时直接把两个口径讲清楚，
// 避免单证员把「航司还没这票的数据」当成系统故障去排查。
function filterTipText() {
  if (state.filter === 'no_data') {
    return '「暂无数据」= 航司系统里还查不到这票（多为还没收运/还没录入，或单号有误），不是系统故障；' +
      '后端会按轮询间隔自动重查，航司有数据后会自动变成正常。'
  }
  if (state.filter === 'error') {
    return '「异常」= 查询本身失败（超时、风控、验证码、页面改版），需要人工处理；点行可看具体原因后重试。'
  }
  return '点行查看详情 · 勾选后可批量清除 · 右键可复制 / 刷新 / 暂停 / 删除'
}

function chipsHtml() {
  return FILTERS
    .map(([id, label]) => `<button type="button" class="chip${state.filter === id ? ' active' : ''}"
      data-action="filter" data-filter="${id}" aria-pressed="${state.filter === id}">${label}</button>`)
    .join('')
}

function tableHeadHtml() {
  return `<thead><tr><th class="col-check" style="width:${CHECK_COLUMN_WIDTH}px">
        <input type="checkbox" class="row-check" id="check-all" data-action="toggle-all"
          aria-label="全选本页提单" title="全选本页提单">
      </th>${listHeadCellsHtml()}</tr></thead>`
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
    return `<tr class="empty-row"><td colspan="${LIST_COLUMNS.length + 1}"><div class="empty-box">
      <div class="loading-box"><span class="spinner spinner-lg" role="status" aria-label="正在读取跟踪列表"></span>
      <span>正在读取跟踪列表…</span></div></div></td></tr>`
  }
  const filtered = state.search !== '' || state.filter !== 'all'
  if (filtered) {
    return `<tr class="empty-row"><td colspan="${LIST_COLUMNS.length + 1}"><div class="empty-box">
      <p>没有匹配的提单；换个关键词，或清除筛选后再看。</p>
      <div class="empty-actions"><button type="button" class="btn btn-secondary btn-sm"
        data-action="empty-clear-filter">清除筛选</button></div>
    </div></td></tr>`
  }
  return `<tr class="empty-row"><td colspan="${LIST_COLUMNS.length + 1}"><div class="empty-box">
    <p>暂无跟踪提单；可以手工新增，或从 Excel 导入一列提单号。</p>
    <div class="empty-actions">
      <button type="button" class="btn btn-primary btn-sm" data-action="open-add">新增提单</button>
      <button type="button" class="btn btn-secondary btn-sm" data-action="open-import">Excel 导入</button>
    </div>
  </div></td></tr>`
}

function shipmentRowHtml(item) {
  const selected = state.selected === item.awb ? ' selected' : ''
  const checked = state.checked.has(item.awb)
  return `<tr data-action="open-detail" data-awb="${esc(item.awb)}" tabindex="0"
      class="${selected.trim()}${checked ? ' is-checked' : ''}" aria-label="提单 ${esc(item.awb)}">
    <td class="col-check">
      <input type="checkbox" class="row-check" data-action="toggle-check" data-awb="${esc(item.awb)}"
        aria-label="选择提单 ${esc(item.awb)}"${checked ? ' checked' : ''}>
    </td>
    ${listCellsHtml(item)}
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
    no_data: counts.no_data,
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
  const tip = $('#filter-tip')
  if (tip) tip.textContent = filterTipText()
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

// 「立即刷新」是否还在跑：本地轮询中，或后端 inflight（定时任务/别人正在查同一票）。
function shipmentChecking(shipment) {
  if (!shipment) return false
  if (state.refreshAwb === shipment.awb && state.refreshPolling) return true
  return Boolean(shipment.checking)
}

// 抽屉里的刷新进度/结果提示。
// 以前点「立即刷新」只 setBanner，而 banner 在抽屉遮罩下面，等于什么反馈都没有。
function refreshNoteHtml(shipment) {
  const checking = shipmentChecking(shipment)
  const mine = state.refreshAwb === shipment.awb && Boolean(state.refreshNote)
  const note = mine ? state.refreshNote : (checking ? '正在查询航司…通常十几秒，最长约 2 分钟' : '')
  if (!note) return ''
  const failed = mine && state.refreshError
  const mark = checking
    ? '<span class="spinner" aria-hidden="true"></span>'
    : icon(failed ? 'alert' : 'check')
  return `<div class="detail-note${failed ? ' is-error' : ''}">${mark}<span>${esc(note)}</span></div>`
}

// 抽屉里解释「最近一次查询为什么没数据」：
// 暂无数据（航司端没有这票，不是故障，等自动重查）与异常（查询失败，需人工处理）分开显示。
function resultNoteHtml(shipment) {
  const meta = resultMeta(shipment)
  if (meta.kind === 'ok') return ''
  const failed = meta.kind === 'error'
  const detail = text(shipment.last_error, '')
  const next = text(shipment.next_check_at, '')
  const lines = [esc(meta.hint)]
  if (detail) lines.push(`航司返回：${esc(detail)}`)
  if (!failed && next) lines.push(`下次自动查询：${esc(next)}`)
  return `<div class="detail-note${failed ? ' is-error' : ' is-info'}">${icon(failed ? 'alert' : 'clock')}
    <span><strong>${esc(meta.label)}</strong>：${lines.join('<br>')}</span></div>`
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
  const checking = shipmentChecking(shipment)
  const children = [
    detailHeroHtml(shipment),
    detailGridHtml(shipment),
    `<div class="detail-actions">
      <button type="button" class="btn btn-primary" data-action="detail-refresh"
        ${checking ? 'disabled' : ''}>${checking
          ? '<span class="spinner" aria-hidden="true"></span>查询中…'
          : `${icon('refresh')}立即刷新`}</button>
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
    refreshNoteHtml(shipment),
    resultNoteHtml(shipment),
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
  // 换一票就清掉上一票的刷新提示（查询还在后台跑时不要动，回来还要接着显示）。
  if (!state.refreshPolling) {
    state.refreshAwb = ''
    state.refreshNote = ''
    state.refreshError = false
  }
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
  // 查询还在后台跑时保留提示，下次打开同一票还能看到结果。
  if (!state.refreshPolling) {
    state.refreshAwb = ''
    state.refreshNote = ''
    state.refreshError = false
  }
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

/* ------------------------------------------------------------ 立即刷新 */

const REFRESH_POLL_INTERVAL = 2000
// 一次航司查询最长盯 2 分钟（WAF 重试、批次多会慢）；超过就交给后台轮询继续。
const REFRESH_POLL_TIMEOUT = 150000
let refreshToken = 0

/** 一票的可比对快照：最后查询/批次/错误任何变化都说明这次查询写库了。 */
function shipmentSnapshot(shipment) {
  if (!shipment) return null
  return {
    checkedAt: text(shipment.last_checked_at, ''),
    error: text(shipment.last_error, ''),
    batches: (shipment.batches || []).map((batch) => [
      text(batch.fetched_at, ''),
      text(batch.arrival_time, ''),
      text(batch.arrival_kind, ''),
      text(batch.status, ''),
      batch.ok === false ? '0' : '1',
      text(batch.error, ''),
    ].join('|')).join(';'),
  }
}

function snapshotChanged(before, after) {
  if (!before || !after) return false
  return before.checkedAt !== after.checkedAt
    || before.error !== after.error
    || before.batches !== after.batches
}

/** 被跳过时把原因说清楚：不在跟踪列表 / 交给浏览器插件 / 已经有一次在跑。 */
function refreshSkipReason(awbNumber, result) {
  const reasons = (result && result.reasons) || {}
  if (reasons[awbNumber]) return reasons[awbNumber]
  const skipped = result && Array.isArray(result.skipped) ? result.skipped : []
  if (skipped.includes(awbNumber)) return '后端没有受理这次刷新，请稍后再试'
  return '后端没有受理这次刷新'
}

/** 「实际落地 2026-12-07 13:57 · 已落地」；没有落地时间就返回空串。 */
function arrivalSummary(shipment) {
  const time = text(shipment.arrival_time, '')
  if (!time) return ''
  const arrivalKind = text(shipment.arrival_kind, '')
  const status = text(shipment.status, '')
  const head = arrivalKind === '实际'
    ? `实际落地 ${time}`
    : arrivalKind
      ? `${arrivalKind}落地 ${time}`
      : `落地 ${time}`
  return status ? `${head} · ${status}` : head
}

function setRefreshNote(awbNumber, note, isError = false) {
  state.refreshAwb = awbNumber
  state.refreshNote = note
  state.refreshError = isError
  if (state.selected === awbNumber) renderDrawer()
}

async function refreshShipment(awbNumber) {
  if (!awbNumber) return
  if (state.refreshPolling) {
    toast({
      type: 'info',
      title: '正在查询',
      desc: `${state.refreshAwb} 还没查完，结果出来会自动更新`,
      duration: 2400,
    })
    return
  }
  const token = ++refreshToken
  let before = state.detail && state.detail.awb === awbNumber ? shipmentSnapshot(state.detail) : null
  state.refreshAwb = awbNumber
  state.refreshPolling = true
  state.refreshError = false
  state.refreshNote = '正在提交刷新…'
  if (state.selected === awbNumber) renderDrawer()
  try {
    // 抽屉没开（列表右键刷新）时先取一次快照，后面才能判断「真的查到新结果了」。
    if (!before) {
      try {
        before = shipmentSnapshot(await api.getShipment(awbNumber))
      } catch (error) {
        before = null
      }
      if (token !== refreshToken) return
    }
    const result = await api.refreshShipment(awbNumber)
    if (token !== refreshToken) return
    const queued = Number(result && result.queued) || 0
    if (!queued) {
      state.refreshPolling = false
      const reason = refreshSkipReason(awbNumber, result)
      setRefreshNote(awbNumber, `没有发起查询：${reason}`, true)
      toast({ type: 'error', title: '没有发起查询', desc: reason, duration: 6000 })
      return
    }
    state.refreshNote = '已提交，正在查询航司…通常十几秒，最长约 2 分钟'
    if (state.selected === awbNumber) renderDrawer()
    toast({ type: 'info', title: '已提交刷新', desc: `${awbNumber} 正在查询航司`, duration: 2400 })
    // 立刻刷一次列表：行内会出现「正在查询」转圈，点完马上有反馈。
    await load({ silent: true })
    if (token !== refreshToken) return
    await pollRefresh(awbNumber, before, token)
  } catch (error) {
    if (token !== refreshToken) return
    state.refreshPolling = false
    setRefreshNote(awbNumber, `提交刷新失败：${error.message}`, true)
    toast({ type: 'error', title: '刷新失败', desc: error.message, duration: 5000 })
  }
}

/** 盯到后端查完（inflight 结束且数据写库），把新落地推到抽屉和列表。 */
async function pollRefresh(awbNumber, before, token) {
  const deadline = Date.now() + REFRESH_POLL_TIMEOUT
  let sawChecking = false
  while (Date.now() < deadline) {
    await new Promise((resolve) => setTimeout(resolve, REFRESH_POLL_INTERVAL))
    if (token !== refreshToken) return
    let shipment = null
    try {
      shipment = await api.getShipment(awbNumber)
    } catch (error) {
      continue // 网络抖动：下一轮再问
    }
    if (token !== refreshToken) return
    if (shipment.checking) {
      sawChecking = true
      continue
    }
    if (!sawChecking && !snapshotChanged(before, shipmentSnapshot(shipment))) continue
    state.refreshPolling = false
    // ApplySuccess/RecordFailure 都会重写 last_error：非空就是这次查失败了。
    const failure = text(shipment.last_error, '')
    const arrival = arrivalSummary(shipment)
    if (state.selected === awbNumber) state.detail = shipment
    if (failure) {
      setRefreshNote(awbNumber, `查询失败：${failure}`, true)
      toast({ type: 'error', title: '刷新失败', desc: failure, duration: 6000 })
    } else {
      setRefreshNote(awbNumber, arrival ? `已更新：${arrival}` : '已更新，航司还没给落地时间')
      toast({
        type: 'success',
        title: '刷新完成',
        desc: arrival ? `${awbNumber} ${arrival}` : `${awbNumber} 已更新，暂无落地时间`,
        duration: 3600,
      })
    }
    load({ silent: true })
    return
  }
  // 超时：查询可能还在跑（WAF 重试），交回后台轮询，界面每 20 秒自动刷。
  state.refreshPolling = false
  setRefreshNote(awbNumber, '查询还没回结果，已转后台继续查，稍后会自动更新')
  toast({ type: 'info', title: '查询还在进行', desc: '后台会继续查，结果出来会自动更新', duration: 5000 })
  load({ silent: true })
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
    const result = await api.refreshAll()
    const queuedCount = Number(result && result.queued) || 0
    if (queuedCount > 0) {
      toast({
        type: 'success',
        title: `已排队 ${queuedCount} 条`,
        desc: '启用中的提单会尽快各查一次',
        duration: 2600,
      })
    } else {
      toast({
        type: 'info',
        title: '没有可刷新的提单',
        desc: '提单都已暂停、已在队列里，或前缀交给浏览器插件查询',
        duration: 3600,
      })
    }
    await load({ silent: true })
  } catch (error) {
    setBanner(`刷新全部失败：${error.message}`, true)
    toast({ type: 'error', title: '刷新全部失败', desc: error.message, duration: 5000 })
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
      ${kpiHtml({ filter: 'error', label: '异常', hint: '查询本身失败（超时/风控/验证码/页面改版），需要人工处理', value: state.summary.counts.error, iconName: 'alert', tone: 'red' })}
      ${kpiHtml({ filter: 'no_data', label: '暂无数据', hint: '航司系统里还没有这票的数据（多为未收运/未录入或单号有误），不是查询失败；后端会自动重查', value: state.summary.counts.no_data, iconName: 'clock', tone: 'muted' })}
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
          <span id="filter-tip">${esc(filterTipText())}</span>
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