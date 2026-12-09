// 工作台「跟踪提单」与「实时查询结果」共用的一份列表定义与单元格渲染。
//
// 两个页面用同一套列、同一套口径（最新落地按 实际 > 预计 > 计划、类型、最后查询、
// 结果、备注），所以同一票在两处看起来完全一致；要改列或改展示只动这一个文件。
// 勾选列只有工作台有，由 dashboard.js 自己拼在行首。

import { esc, tag } from './core.js'
import { flightInfo, kind, kindTone, pieces, resultMeta, statusTone, text } from './format.js'

/**
 * 列表列定义（列序、表头、列宽）。
 *
 * 工作台「跟踪提单」和实时查询「查询结果」共用这一套列：航班号 / 起飞站 / 目的站 /
 * 起飞时间就是实时查询列表原来的那四列，工作台按批次汇总后显示，所以两边看到的是
 * 同一张表的同一批列（工作台多一列勾选）。
 *
 * 列宽按真实内容实测（表格是 table-layout:fixed + nowrap + ellipsis，宽度不够会直接
 * 截断成「2026-12-01 12:…」）：
 *   - 时间列要放得下 "2026-12-01 12:45"（等宽字体约 138px，含左右各 14px 内边距）；
 *   - 「最新落地」还要多放一枚口径小标签（预计/计划），再加约 36px；
 *   - 「类型」是带内边距的标签，两字标签约 77px。
 * 改宽度时同步核对这两列，别让时间再被截断。
 */
export const LIST_COLUMNS = [
  { key: 'awb', title: '提单号', width: 142 },
  { key: 'airline', title: '航司', width: 138 },
  { key: 'flight', title: '航班号', width: 120 },
  { key: 'origin', title: '起飞站', width: 68 },
  { key: 'destination', title: '目的站', width: 68 },
  { key: 'status', title: '状态', width: 108 },
  { key: 'batch', title: '分批', width: 68 },
  { key: 'pieces', title: '件数', width: 76, numeric: true },
  { key: 'departure', title: '起飞时间', width: 150 },
  { key: 'arrival', title: '最新落地', width: 184 },
  { key: 'kind', title: '类型', width: 80 },
  { key: 'last_checked', title: '最后查询', width: 148 },
  { key: 'result', title: '结果', width: 104 },
  { key: 'note', title: '备注', width: 118 },
]

/** 表头单元格（不含勾选列）；外层 <tr> 由页面自己包。 */
export function listHeadCellsHtml() {
  return LIST_COLUMNS.map((column) => `<th${column.numeric ? ' class="num"' : ''}
    style="width:${column.width}px">${column.title}</th>`).join('')
}

/** 整张表头（没有勾选列的表格直接用）。 */
export function listHeadHtml() {
  return `<thead><tr>${listHeadCellsHtml()}</tr></thead>`
}

/**
 * 最新落地：没有实际落地时间时显示预计（再没有显示计划），
 * 单元格带口径小标签与 tooltip，避免被当成「已实际落地」。
 */
function arrivalCellHtml(item) {
  const arrival = text(item.arrival_time, '—')
  const arrivalKind = text(item.arrival_kind, '')
  if (arrival === '—') {
    return `<span class="faint" title="航司暂未给出落地时间">—</span>`
  }
  const tone = arrivalKind === '实际' ? 'actual' : 'other'
  const title = arrivalKind === '实际'
    ? '实际落地时间'
    : arrivalKind === '预计'
      ? '实际落地未出，显示预计落地时间'
      : arrivalKind === '计划'
        ? '尚无预计时间，显示计划落地时间'
        : '航司给出落地时间，但未标注口径'
  const hint = arrivalKind === '实际' || arrivalKind === ''
    ? ''
    : `<em class="arrival-hint">${esc(arrivalKind)}</em>`
  return `<span class="arrival ${tone}" title="${esc(title)}">${hint}${esc(arrival)}</span>`
}

/**
 * 一条提单的数据单元格（不含行首勾选列）。
 * 字段约定与工作台列表一致：awb / airline_name / status / is_split / batch_count /
 * pieces / arrival_time / arrival_kind / last_checked_at / last_error / note / stop_reason；
 * 航班四列由 flightInfo(item) 给出：实时查询直接用汇总好的字段，工作台从 batches 汇总
 * （可选 awb_hint 用来在提单号的悬停提示里补一句明细）。
 */
export function listCellsHtml(item) {
  const result = resultMeta(item)
  const failed = result.kind === 'error'
  const status = text(item.status, '—')
  const statusCell = status === '—'
    ? '<span class="faint">—</span>'
    : tag(status, statusTone(status))
  const batchCell = item.is_split
    ? tag(`${item.batch_count} 批`, 'amber')
    : '<span class="faint">—</span>'
  const kindValue = kind(item.arrival_kind)
  const kindCell = kindValue === '—'
    ? '<span class="faint">—</span>'
    : tag(kindValue, kindTone(kindValue))
  const flight = flightInfo(item)
  const flightCell = flight.flight_no
    ? `<span class="cell-mono" title="${esc(flight.hint || flight.flight_no)}">${esc(flight.flight_no)}</span>`
    : '<span class="faint">—</span>'
  const originCell = flight.origin
    ? `<span title="${esc(flight.origin)}">${esc(flight.origin)}</span>`
    : '<span class="faint">—</span>'
  const destinationCell = flight.destination
    ? `<span title="${esc(flight.destination)}">${esc(flight.destination)}</span>`
    : '<span class="faint">—</span>'
  const departureCell = flight.departure_time
    ? `<span class="cell-mono">${esc(flight.departure_time)}</span>`
    : '<span class="faint">—</span>'
  const note = text(item.note, '')
  const stopReason = text(item.stop_reason, '')
  const noteText = note || (stopReason ? '自动停止' : '—')
  const noteTitle = note || stopReason || ''
  const resultCell = tag(result.label, result.tone)
  const resultTitle = [result.label + (item.last_error ? '：' + text(item.last_error, '') : ''), result.hint]
    .filter(Boolean)
    .join('\n')
  const hint = flight.hint || text(item.awb_hint, '')
  const awbTitle = `点击复制提单号 ${item.awb}${hint ? ` · ${hint}` : ''}`
  // 正在查询（手动刷新/定时任务）：行内给个转圈，不然点了刷新列表看不出任何变化。
  const checkingDot = item.checking
    ? '<span class="checking-dot" title="正在查询航司"><span class="spinner" role="status" aria-label="正在查询航司"></span></span>'
    : ''
  // 提单号后面的小圆点：红点=查询失败，灰点=航司暂无数据（不是故障）。
  const resultDot = result.kind === 'error'
    ? '<span class="err-dot" title="最近一次查询失败（异常）"></span>'
    : result.kind === 'no_data'
      ? '<span class="err-dot is-muted" title="航司端暂无这票数据（不是查询失败）"></span>'
      : ''

  return `<td><span class="awb-cell"><span class="awb" data-action="copy-awb" data-awb="${esc(item.awb)}"
      title="${esc(awbTitle)}" role="button" tabindex="-1">${esc(item.awb)}</span>
    ${resultDot}
    ${checkingDot}</span></td>
  <td title="${esc(text(item.airline_name, ''))}">${esc(text(item.airline_name, '—'))}</td>
  <td>${flightCell}</td>
  <td>${originCell}</td>
  <td>${destinationCell}</td>
  <td title="${esc(text(item.status, ''))}">${statusCell}</td>
  <td>${batchCell}</td>
  <td class="num"><span class="mono">${esc(pieces(item.pieces))}</span></td>
  <td>${departureCell}</td>
  <td>${arrivalCellHtml(item)}</td>
  <td>${kindCell}</td>
  <td class="cell-muted" title="${esc(text(item.last_checked_at, ''))}">${esc(text(item.last_checked_at, '—'))}</td>
  <td title="${esc(resultTitle)}">${resultCell}</td>
  <td class="cell-muted" title="${esc(noteTitle)}">${esc(noteText)}</td>`
}