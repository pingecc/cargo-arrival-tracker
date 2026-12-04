// 实时查询页：单票实时 / 多票批量轮询；结果可一键加入跟踪。

import {
  $, action, api, bannerHtml, esc, icon, setBanner, state, tag, toast,
} from './core.js'
import {
  kind, kindTone, parseAWBs, pieces, statusTone, text,
} from './format.js'
import { load as loadDashboard } from './dashboard.js'

const COLUMNS = [
  { title: '#', width: 44, numeric: true },
  { title: '提单号', width: 132 },
  { title: '分批', width: 62 },
  { title: '航司', width: 130 },
  { title: '航班号', width: 110 },
  { title: '起飞站', width: 72 },
  { title: '目的站', width: 72 },
  { title: '件数', width: 66 },
  { title: '起飞时间', width: 130 },
  { title: '落地时间', width: 130 },
  { title: '类型', width: 62 },
  { title: '状态', width: 90 },
  { title: '结果', width: 100 },
]

let queryController = null

function queryCountText() {
  const count = parseAWBs(state.queryInput).length
  if (count === 0) return '支持逗号、空格或换行分隔；前缀 3 位为航司代码。'
  if (count === 1) return '已识别 1 个提单号 · 单票实时查询'
  return `已识别 ${count} 个提单号 · 批量查询，可追踪进度`
}

function queryRowHtml(item, index) {
  const seq = item.seq === null || item.seq === undefined ? index + 1 : item.seq
  const batch = text(item.batch_label, '—')
  const kindValue = kind(item.arrival_kind)
  const status = text(item.status, '—')
  const ok = Boolean(item.ok)
  const error = text(item.error, '')
  return `<tr>
    <td class="num"><span class="mono muted">${esc(seq)}</span></td>
    <td><span class="mono" style="font-weight:600">${esc(item.awb)}</span></td>
    <td>${batch === '—' ? '<span class="faint">—</span>' : tag(batch, 'blue')}</td>
    <td title="${esc(text(item.airline_name, ''))}">${esc(text(item.airline_name, '—'))}</td>
    <td class="cell-mono">${esc(text(item.flight_no, '—'))}</td>
    <td>${esc(text(item.origin, '—'))}</td>
    <td>${esc(text(item.destination, '—'))}</td>
    <td class="cell-mono">${esc(pieces(item.pieces))}</td>
    <td class="cell-mono">${esc(text(item.departure_time, '—'))}</td>
    <td>${text(item.arrival_time, '—') === '—'
      ? '<span class="faint">—</span>'
      : `<span class="cell-mono">${esc(item.arrival_time)}</span>`}</td>
    <td>${kindValue === '—' ? '<span class="faint">—</span>' : tag(kindValue, kindTone(kindValue))}</td>
    <td>${status === '—' ? '<span class="faint">—</span>' : tag(status, statusTone(status))}</td>
    <td title="${esc(error)}">${ok ? tag('成功', 'green') : tag('失败', 'red')}</td>
  </tr>`
}

function rowsHtml() {
  if (!state.queryRows.length) {
    return `<tr class="empty-row"><td colspan="${COLUMNS.length}"><div class="empty-box">
      <p>还没有查询结果。输入提单号后点「开始查询」。</p>
    </div></td></tr>`
  }
  return state.queryRows.map(queryRowHtml).join('')
}

function headHtml() {
  return `<thead><tr>${COLUMNS.map((column) => `<th${column.numeric ? ' class="num"' : ''}
    style="width:${column.width}px">${column.title}</th>`).join('')}</tr></thead>`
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
          <p>查询结果可一键加入跟踪；分批运单按趟次分行</p>
        </div>
        <span class="muted small" id="query-rows">${state.queryRows.length} 行</span>
      </div>
      <div class="table-wrap query-table-wrap">
        <table class="dt query-table" aria-label="实时查询结果">
          ${headHtml()}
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
  if (add) add.disabled = state.queryBusy || state.queryRows.length === 0
}

function syncRows() {
  const body = $('#query-body')
  if (body) body.innerHTML = rowsHtml()
  const count = $('#query-rows')
  if (count) count.textContent = `${state.queryRows.length} 行`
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
      state.queryProgress = `查询完成，共 ${results.length} 行`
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

function unmount() {
  // 离开页面不取消查询：后端任务继续跑，回到页面还能看到进度。
}

export function onKey() {
  return false
}

action('query-run', () => runQuery())
action('query-cancel', () => cancelQuery())
action('query-add', () => addQueryResults())
action('query-clear', () => clearQuery())

export { unmount }