// 列表列宽回归用例：表格是 table-layout:fixed + nowrap + ellipsis，
// 列宽不够时时间会直接截断（曾出现「2026-12-01 12:…」），所以在测试里守住下限。
//   node --test internal/webui/tests/listview.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'

import { LIST_COLUMNS, listCellsHtml, listHeadCellsHtml } from '../static/assets/listview.js'

const widthOf = (key) => LIST_COLUMNS.find((column) => column.key === key)?.width ?? 0

// 时间列的字体是 12.5px 等宽：单字符按 0.6em（7.5px）估，左右内边距各 14px。
const CELL_PADDING = 28
const CHAR_WIDTH = 7.5
// 「最新落地」在时间前还有一枚「预计 / 计划」小标签（含间距）。
const KIND_HINT = 36
const SAMPLE_TIME = '2026-12-01 12:45'
const needWidth = (text, extra = 0) => Math.ceil(text.length * CHAR_WIDTH + CELL_PADDING + extra)

test('起飞时间列放得下完整时间', () => {
  assert.ok(
    widthOf('departure') >= needWidth(SAMPLE_TIME),
    `起飞时间列宽 ${widthOf('departure')} 放不下 ${SAMPLE_TIME}（至少 ${needWidth(SAMPLE_TIME)}）`,
  )
})

test('最新落地列放得下完整时间与口径标签', () => {
  assert.ok(
    widthOf('arrival') >= needWidth(SAMPLE_TIME, KIND_HINT),
    `最新落地列宽 ${widthOf('arrival')} 放不下「预计 ${SAMPLE_TIME}」（至少 ${needWidth(SAMPLE_TIME, KIND_HINT)}）`,
  )
})

test('表头把列宽内联到 th 上（表格靠它排版）', () => {
  const head = listHeadCellsHtml()
  for (const column of LIST_COLUMNS) {
    assert.ok(head.includes(`width:${column.width}px`), `${column.title} 缺少列宽`)
  }
})

test('城市名被截断时仍能悬停看全', () => {
  const cells = listCellsHtml({
    awb: '784-85834906',
    airline_name: '中国南方航空',
    status: '已交付',
    is_split: false,
    pieces: 81,
    arrival_time: '2026-11-17 17:39',
    arrival_kind: '实际',
    last_checked_at: '2026-12-09 09:04',
    batches: [{
      flight_no: 'CZ487',
      origin: 'SHANGHAI PUDONG',
      destination: 'TORONTO PEARSON',
      departure_time: '2026-11-15 15:54',
    }],
  })
  assert.ok(cells.includes('title="SHANGHAI PUDONG"'), '起飞站缺少悬停提示')
  assert.ok(cells.includes('title="TORONTO PEARSON"'), '目的站缺少悬停提示')
  // 时间本身必须原样输出，不能被省略或换行
  assert.ok(cells.includes('2026-11-15 15:54'), '起飞时间被改写')
  assert.ok(cells.includes('2026-11-17 17:39'), '落地时间被改写')
})