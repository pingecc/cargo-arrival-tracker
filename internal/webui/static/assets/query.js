// 实时查询页：单票实时 / 多票批量轮询；结果按票汇总后与工作台「跟踪提单」同一套列展示，
// 可一键加入跟踪、导出 Excel。

import {
  $, action, api, bannerHtml, esc, icon, saveBlob, setBusyButton, setBanner, state, toast,
} from './core.js'
import { downloadFileName, fileStamp, groupQueryRows, parseAWBs } from './format.js'
import { LIST_COLUMNS, listCellsHtml, listHeadHtml } from './listview.js'
import { load as loadDashboard } from './dashboard.js'

let queryController = null
let exportBusy = false

function queryCountText() {
  const count = parseAWBs(state.queryInput).length
  if (count === 0) return '支持逗号、空格或换行分隔；前缀 3 位为航司代码。'
  if (count === 1) return '已识别 1 个提单号 · 单票实时查询'
  return `已识别 ${count} 个提单号 · 批量查询，可追踪进度`
}

/** 结果统计：票数按提单算，行数是后端返回的原始记录数（分批一票多行）。 */
function rowsCountText() {
  return `${state.queryTickets.length} 票 · ${state.queryRows.length} 行`
}

/** 查询结果一行 = 一张提单（分批/多记录已在 groupQueryRows 里汇总）。 */
function ticketRowHtml(ticket) {
  return `<tr>${listCellsHtml(ticket)}</tr>`
}

function rowsHtml() {
  if (!state.queryTickets.length) {
    return `<tr class="empty-row"><td colspan="${LIST_COLUMNS.length}"><div class="empty-box">
      <p>还没有查询结果。输入提单号后点「开始查询」。</p>
    </div></td></tr>`
  }
  return state.queryTickets.map(ticketRowHtml).join('')
}

export function mount(host) {
  host.innerHTML = `<div class="page page-scroll">
    <div class="banner-slot">${bannerHtml()}</div>
    <section class="card query-panel">
      <div class="card-head">
        <div class="card-titles">
          <h2>实时查询</h2>
          <p>输入一个或多个提单号，直接查询航司当前落地信息</p>
        </div>
      </div>
      <div class="card-body">
        <textarea class="textarea" id="query-input" placeholder="160-19553936&#10;180-65710223"
          aria-label="提单号，一行一个">${esc(state.queryInput)}</textarea>
        <span class="query-count" id="query-count">${esc(queryCountText())}</span>
        <div class="form-row">
          <button type="button" class="btn btn-primary btn-lg" data-action="query-run" id="query-run"></button>
          <button type="button" class="btn btn-ghost btn-lg" data-action="query-cancel" id="query-cancel">取消</button>
          <button type="button" class="btn btn-secondary btn-lg" data-action="query-add">${icon('plus')}全部加入跟踪</button>
          <button type="button" class="btn btn-ghost btn-lg" data-action="query-clear">清空</button>
        </div>
        <span class="query-notice" id="query-notice">${esc(state.queryNotice)}</span>
        <span class="query-progress" id="query-progress">${esc(state.queryProgress)}</span>
      </div>
    </section>
    <section class="card query-result-card">
      <div class="card-head">
        <div class="card-titles">
          <h2>查询结果</h2>
          <p>按票汇总，列与工作台「跟踪提单」一致；可一键加入跟踪</p>
        </div>
        <div class="card-actions">
          <span class="muted small" id="query-rows">${esc(rowsCountText())}</span>
          <button type="button" class="btn btn-secondary btn-sm" data-action="query-export" id="query-export"
            title="把当前查询结果导出成 Excel（与工作台跟踪列表同一套列，含查询失败原因）">${icon('download')}导出 Excel</button>
        </div>
      </div>
      <div class="table-wrap query-table-wrap">
        <table class="dt query-table" aria-label="实时查询结果">
          ${listHeadHtml()}
          <tbody id="query-body">${rowsHtml()}</tbody>
        </table>
      </div>
    </section>
  </div>`

  const input = $('#query-input')
  if (input) {
    input.addEventListener('input', () => {
      state.queryInput = input.value
      syncCount()
      syncButtons()
    })
    input.addEventListener('keydown', (event) => {
      if ((event.ctrlKey || event.metaKey) && event.key === 'Enter') {
        event.preventDefault()
        runQuery()
      }
    })
    input.focus()
  }
  syncAll()
}

function syncCount() {
  const node = $('#query-count')
  if (node) node.textContent = queryCountText()
}

function syncButtons() {
  const run = $('#query-run')
  if (run) {
    run.disabled = state.queryBusy || parseAWBs(state.queryInput).length === 0
    run.innerHTML = state.queryBusy
      ? '<span class="spinner" role="status" aria-label="查询中"></span><span>查询中…</span>'
      : `${icon('search')}开始查询`
  }
  const cancel = $('#query-cancel')
  if (cancel) cancel.disabled = !state.queryBusy
  const add = $('[data-action="query-add"]')
  if (add) add.disabled = state.queryBusy || state.queryTickets.length === 0
  const exportButton = $('#query-export')
  if (exportButton) {
    exportButton.disabled = exportBusy || state.queryBusy || state.queryTickets.length === 0
  }
}

function syncRows() {
  const body = $('#query-body')
  if (body) body.innerHTML = rowsHtml()
  const count = $('#query-rows')
  if (count) count.textContent = rowsCountText()
}

function syncProgress() {
  const notice = $('#query-notice')
  if (notice) notice.textContent = state.queryNotice
  const progress = $('#query-progress')
  if (progress) progress.textContent = state.queryProgress
}

function syncAll() {
  syncCount()
  syncButtons()
  syncRows()
  syncProgress()
}

function setRows(rows) {
  state.queryRows = Array.isArray(rows) ? rows : []
  state.queryTickets = groupQueryRows(state.queryRows)
  syncRows()
}

function sleep(ms, signal) {
  return new Promise((resolve, reject) => {
    const timer = setTimeout(resolve, ms)
    if (!signal) return
    const onAbort = () => {
      clearTimeout(timer)
      reject(new DOMException('aborted', 'AbortError'))
    }
    if (signal.aborted) onAbort()
    else signal.addEventListener('abort', onAbort, { once: true })
  })
}

function finishQuery(seq) {
  if (seq !== state.querySeq) return false
  state.queryBusy = false
  syncButtons()
  return true
}

async function pollBatch(jobId, seq, signal) {
  while (true) {
    await sleep(800, signal)
    if (seq !== state.querySeq) return
    const snapshot = await api.batchStatus(jobId, signal)
    if (seq !== state.querySeq) return
    state.queryProgress = `已完成 ${snapshot.done}/${snapshot.total} 票 · ${snapshot.rows} 行`
    setRows(snapshot.results)
    syncProgress()
    if (snapshot.status !== 'running') {
      state.queryProgress = `批量查询完成：${snapshot.total} 票 · ${snapshot.results?.length || 0} 行`
      syncProgress()
      return
    }
  }
}

async function runQuery() {
  if (state.queryBusy) return
  const awbs = parseAWBs(state.queryInput)
  if (!awbs.length) {
    state.queryNotice = '请先输入提单号'
    syncProgress()
    return
  }
  if (awbs.length > 1000) {
    state.queryNotice = '单次最多查询 1000 条，请分批处理'
    syncProgress()
    return
  }
  if (queryController) queryController.abort()
  const controller = new AbortController()
  queryController = controller
  const seq = ++state.querySeq
  setRows([])
  state.queryBusy = true
  state.queryNotice = ''
  state.queryProgress = '已提交查询…'
  syncAll()

  try {
    if (awbs.length === 1) {
      const results = await api.query(awbs[0], controller.signal)
      if (seq !== state.querySeq) return
      setRows(results)
      state.queryProgress = `查询完成：${state.queryTickets.length} 票 · ${results.length} 行`
      syncProgress()
      return
    }

    const job = await api.startBatch(awbs, controller.signal)
    if (seq !== state.querySeq) return
    await pollBatch(job.job_id, seq, controller.signal)
  } catch (error) {
    if (seq !== state.querySeq) return
    if (error.message === '请求已取消') return
    state.queryNotice = `查询失败：${error.message}`
    syncProgress()
    setBanner(`实时查询失败：${error.message}`, true)
  } finally {
    if (finishQuery(seq)) queryController = null
  }
}

function cancelQuery() {
  state.querySeq += 1
  if (queryController) {
    queryController.abort()
    queryController = null
  }
  state.queryBusy = false
  state.queryProgress = '已取消当前等待；后端批量任务可能仍在运行'
  syncAll()
}

async function addQueryResults() {
  if (!state.queryRows.length) {
    state.queryNotice = '没有可加入跟踪的查询结果'
    syncProgress()
    return
  }
  const seen = new Set()
  const awbs = []
  for (const row of state.queryRows) {
    if (!row.awb || seen.has(row.awb)) continue
    seen.add(row.awb)
    awbs.push(row.awb)
  }
  state.queryProgress = '正在加入跟踪…'
  syncProgress()
  try {
    const result = await api.addShipments(awbs, '实时查询加入')
    state.queryProgress = `已加入 ${result.added?.length || 0} 条，已存在 ${result.existing?.length || 0} 条，无效 ${result.invalid?.length || 0} 条`
    syncProgress()
    toast({
      type: 'success',
      title: `已加入 ${result.added?.length || 0} 条跟踪`,
      desc: `已存在 ${result.existing?.length || 0} 条，无效 ${result.invalid?.length || 0} 条`,
      duration: 3000,
    })
    loadDashboard({ silent: true })
  } catch (error) {
    state.queryNotice = `加入跟踪失败：${error.message}`
    syncProgress()
    setBanner(`加入跟踪失败：${error.message}`, true)
  }
}

function clearQuery() {
  state.querySeq += 1
  if (queryController) {
    queryController.abort()
    queryController = null
  }
  state.queryInput = ''
  state.queryBusy = false
  state.queryNotice = ''
  state.queryProgress = ''
  setRows([])
  const input = $('#query-input')
  if (input) input.value = ''
  syncAll()
}

/* ------------------------------------------------------------------ 导出 */

/**
 * 导出用的行：只带后端要渲染进表里的字段（航班 / 航线在页面上也有列，
 * 导出的「航班号 / 起飞站 / 目的站」同样要用，所以一起传）。
 */
function exportPayload(tickets) {
  return tickets.map((ticket) => ({
    awb: ticket.awb,
    airline_code: ticket.airline_code,
    airline_name: ticket.airline_name,
    status: ticket.status,
    is_split: ticket.is_split,
    batch_count: ticket.batch_count,
    pieces: ticket.pieces,
    flight_no: ticket.flight_no,
    origin: ticket.origin,
    destination: ticket.destination,
    arrival_time: ticket.arrival_time,
    arrival_kind: ticket.arrival_kind,
    actual_arrival: ticket.actual_arrival,
    estimated_arrival: ticket.estimated_arrival,
    planned_arrival: ticket.planned_arrival,
    last_checked_at: ticket.last_checked_at,
    source_url: ticket.source_url,
    ok: ticket.ok,
    error: ticket.last_error,
    last_error_kind: ticket.last_error_kind,
  }))
}

/**
 * 导出屏幕上这份查询结果（后端不重新查航司，只按传过去的行生成文件）。
 *
 * Excel 与工作台「跟踪提单」导出是同一套列（同一个后端生成器），两份文件可以直接拼；
 * 已经在跟踪表里的票，导出时还会带上跟踪状态、备注与加入时间。
 */
async function exportQueryResults(button) {
  if (exportBusy || state.queryBusy) return
  const tickets = state.queryTickets
  if (!tickets.length) {
    toast({ type: 'info', title: '还没有可导出的查询结果', duration: 2400 })
    return
  }
  exportBusy = true
  setBusyButton(button, true, '导出中…')
  syncButtons()
  const stamp = fileStamp()
  const fallback = `实时查询-${stamp}.xlsx`
  try {
    const response = await api.exportResults(exportPayload(tickets), {
      title: `实时查询结果 · ${tickets.length} 票 · ${state.queryRows.length} 行`,
      filename: fallback,
      filterLabel: '实时查询结果',
    })
    const exported = Number(response.headers.get('X-Export-Rows')) || tickets.length
    saveBlob(
      await response.blob(),
      downloadFileName(response.headers.get('Content-Disposition'), stamp, fallback),
    )
    toast({
      type: 'success',
      title: `已导出 ${exported} 票`,
      desc: `范围：当前查询结果 · ${state.queryRows.length} 行数据`,
      duration: 3200,
    })
  } catch (error) {
    setBanner(`导出失败：${error.message}`, true)
  } finally {
    exportBusy = false
    setBusyButton(button, false)
    syncButtons()
  }
}

function unmount() {
  // 离开页面不取消查询：后端任务继续跑，回到页面还能看到进度。
}

export function onKey() {
  return false
}

action('query-run', () => runQuery())
action('query-cancel', () => cancelQuery())
action('query-add', () => addQueryResults())
action('query-export', (element) => exportQueryResults(element))
action('query-clear', () => clearQuery())

export { unmount }