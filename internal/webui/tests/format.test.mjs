// 纯函数单测（不需要 npm）：在仓库根目录执行
//   node --test internal/webui/tests/format.test.mjs
import test from 'node:test'
import assert from 'node:assert/strict'

import {
  batchTitle,
  downloadFileName,
  eventLabels,
  FILTERS,
  filterLabel,
  fileStamp,
  flightInfo,
  groupQueryRows,
  maskURL,
  notificationLine,
  notificationStatus,
  pageCount,
  pagerSummary,
  parseAWBs,
  pieces,
  splitMail,
  statusTone,
  visiblePages,
} from '../static/assets/format.js'

test('parseAWBs 支持空格/逗号/换行/中文标点，并去重转大写', () => {
  assert.deepEqual(
    parseAWBs(' a-1, b-2\nA-1; c-3，d-4；e-5\t f-6\n\n'),
    ['A-1', 'B-2', 'C-3', 'D-4', 'E-5', 'F-6'],
  )
  assert.deepEqual(parseAWBs(''), [])
  assert.deepEqual(parseAWBs(null), [])
})

test('pieces 空值显示破折号', () => {
  assert.equal(pieces(null), '—')
  assert.equal(pieces(41), '41 件')
})

test('maskURL 只露出 key 的首尾，长地址截断', () => {
  assert.equal(
    maskURL('https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abcdef1234567890'),
    'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=abc****890',
  )
  assert.equal(maskURL('https://example.com/' + 'x'.repeat(60)).endsWith('…'), true)
  assert.equal(maskURL(''), '')
})

test('batchTitle 有/无批次号', () => {
  assert.equal(batchTitle('1/2', 0), '第1批 · 1/2')
  assert.equal(batchTitle(null, 2), '第3批')
})

test('状态与落地类型色调', () => {
  assert.equal(statusTone('已落地'), 'green')
  assert.equal(statusTone('运输中'), 'blue')
  assert.equal(statusTone('延误'), 'red')
  assert.equal(notificationStatus('failed').tone, 'red')
  assert.equal(notificationStatus('unknown').text, 'unknown')
})

test('分页摘要与页码', () => {
  assert.equal(pageCount(0, 20), 1)
  assert.equal(pageCount(41, 20), 3)
  assert.equal(pagerSummary(41, 2, 20, 20), '第 21-40 条 · 共 41 条 · 3 页')
  assert.equal(pagerSummary(0, 1, 20, 0), '暂无数据')
  assert.deepEqual(visiblePages(1, 3), [1, 2, 3])
  assert.deepEqual(visiblePages(6, 10), [4, 5, 6, 7, 8])
  assert.deepEqual(visiblePages(10, 10), [6, 7, 8, 9, 10])
})

test('事件与通知摘要文案', () => {
  assert.deepEqual(eventLabels(['split']), ['分批通知'])
  assert.deepEqual(eventLabels(['split', 'landed']), ['分批通知', '全部落地'])
  assert.deepEqual(eventLabels([]), ['分批通知'])
  assert.equal(
    notificationLine({ created_at: '2026-11-24 14:00:00', event: 'landed', webhook_name: '群 A', status: 'sent' }),
    '2026-11-24 14:00:00 · 落地 · 群 A · 已发送',
  )
})

test('筛选标签与导出文件名', () => {
  assert.equal(FILTERS.length, 7)
  assert.equal(filterLabel('all'), '全部')
  assert.equal(filterLabel('paused'), '已暂停')
  assert.equal(filterLabel('error'), '异常')
  assert.equal(filterLabel('no_data'), '暂无数据')
  assert.equal(filterLabel('unknown'), '全部')

  assert.equal(fileStamp(new Date(2026, 11, 2, 9, 5, 7)), '20261202-090507')
  assert.equal(
    downloadFileName('attachment; filename*=UTF-8\'\'%E8%B7%9F%E8%B8%AA%E6%8F%90%E5%8D%95.xlsx'),
    '跟踪提单.xlsx',
  )
  assert.equal(downloadFileName('attachment; filename="tracking.xlsx"'), 'tracking.xlsx')
  // 没有响应头或编码异常时退回本地文件名。
  assert.equal(downloadFileName('', '20261202-090507'), '跟踪提单-20261202-090507.xlsx')
  assert.equal(
    downloadFileName('attachment; filename*=UTF-8\'\'%E0%A4%A', '20261202-090507'),
    '跟踪提单-20261202-090507.xlsx',
  )
  // 实时查询页可以用自己的兜底文件名。
  assert.equal(
    downloadFileName('', '20261202-090507', '实时查询-20261202-090507.xlsx'),
    '实时查询-20261202-090507.xlsx',
  )
  assert.equal(
    downloadFileName('attachment; filename*=UTF-8\'\'%E0%A4%A', '20261202-090507', '实时查询.xlsx'),
    '实时查询.xlsx',
  )
})

const SPLIT_SHIPMENT = {
  awb: '160-19553936',
  pieces: 47,
  is_split: true,
  batches: [
    { batch_label: '1/2', pieces: 41, arrival_time: '2026-11-11 21:25', arrival_kind: '实际', ok: true },
    { batch_label: '2/2', pieces: 6, arrival_time: '2026-11-13 08:10', arrival_kind: '预计', ok: true },
  ],
}

test('splitMail 按批次数据生成中英文分批邮件', () => {
  const en = splitMail(SPLIT_SHIPMENT, 'en')
  assert.equal(en.subject, 'Partial Arrival Notice – AWB 160-19553936')
  assert.match(en.body, /The first batch of 41 pieces has arrived successfully on 2026-11-11 at 21:25\./)
  assert.match(en.body, /The remaining 6 pieces are expected to arrive on 2026-11-13 at 08:10\./)

  const zh = splitMail(SPLIT_SHIPMENT, 'zh')
  assert.equal(zh.subject, '分批到货通知 – 提单 160-19553936')
  assert.match(zh.body, /首批 41 件已顺利到达（2026-11-11 21:25）。/)
  assert.match(zh.body, /剩余 6 件预计 2026-11-13 08:10 到达。/)
})

test('splitMail 两批以上列出每批预计到达时间', () => {
  const shipment = {
    awb: '999-00000003',
    pieces: 30,
    batches: [
      { pieces: 10, arrival_time: '2026-11-11 10:00', arrival_kind: '实际', ok: true },
      { pieces: 12, arrival_time: '2026-11-13 08:00', arrival_kind: '预计', ok: true },
      { pieces: 8, arrival_time: '2026-11-15 09:00', arrival_kind: '预计', ok: true },
    ],
  }
  const en = splitMail(shipment, 'en')
  assert.match(en.body, /The remaining 20 pieces will arrive in 2 batches:/)
  assert.match(en.body, /- Batch 2: 12 pieces, expected on 2026-11-13 at 08:00/)
  assert.match(en.body, /- Batch 3: 8 pieces, expected on 2026-11-15 at 09:00/)

  const zh = splitMail(shipment, 'zh')
  assert.match(zh.body, /剩余 20 件分 2 批到达：/)
  assert.match(zh.body, /第3批：8 件，预计 2026-11-15 09:00 到达；/)
})

test('splitMail 首批优先取实际落地批次，缺数据留占位符', () => {
  // 第一批还没实际落地，第二批已到：首批应取第二批（实际落地那批）。
  const reversed = {
    awb: '999-00000004',
    pieces: 10,
    batches: [
      { pieces: 4, arrival_time: '2026-11-20 10:00', arrival_kind: '预计', ok: true },
      { pieces: 6, arrival_time: '2026-11-18 09:00', arrival_kind: '实际', ok: true },
    ],
  }
  const zh = splitMail(reversed, 'zh')
  assert.match(zh.body, /首批 6 件已顺利到达（2026-11-18 09:00）。/)
  assert.match(zh.body, /剩余 4 件预计 2026-11-20 10:00 到达。/)

  // 航司没给件数和时间：留在 ____ 里让用户复制前补。
  const thin = {
    awb: '999-00000005',
    pieces: 10,
    batches: [
      { arrival_kind: '实际', ok: true },
      { ok: false, error: '查询失败' },
    ],
  }
  const mail = splitMail(thin, 'zh')
  assert.equal(mail.subject, '分批到货通知 – 提单 999-00000005')
  assert.match(mail.body, /____/)
})

/* --------------------------------------------------------- 实时查询结果汇总 */

function queryRecord(patch) {
  return {
    airline_code: '160',
    airline_name: '国泰货运',
    status: '预计到达',
    fetched_at: '2026-11-13 15:00:00',
    source_url: '/demo/track/160',
    ok: true,
    error: null,
    ...patch,
  }
}

test('groupQueryRows 按票汇总，口径与工作台跟踪列表一致', () => {
  const rows = [
    // 一票两批：一批已实际落地、一批预计
    queryRecord({
      awb: '160-19553936', batch_label: '1/2', pieces: 41, flight_no: 'CX001',
      origin: 'HKG', destination: 'PVG', departure_time: '2026-11-11 08:00',
      arrival_time: '2026-11-11 21:25', arrival_kind: '实际',
    }),
    queryRecord({
      awb: '160-19553936', batch_label: '2/2', pieces: 6, flight_no: 'CX002',
      origin: 'PVG', destination: 'JFK', departure_time: '2026-11-12 02:00',
      arrival_time: '2026-11-13 08:10', arrival_kind: '预计',
    }),
    // 单票、整票实际落地
    queryRecord({
      awb: '888-12345678', airline_code: '888', airline_name: '演示航空', status: '已落地',
      pieces: 12, flight_no: 'D8123', origin: 'PVG', destination: 'FRA',
      arrival_time: '2026-11-20 10:00', arrival_kind: '实际',
    }),
    // 完全查不到的票
    { awb: '999-12345678', ok: false, error: '未找到该提单的航司规则' },
  ]

  const tickets = groupQueryRows(rows)
  assert.equal(tickets.length, 3)
  assert.deepEqual(tickets.map((item) => item.awb), ['160-19553936', '888-12345678', '999-12345678'])

  const split = tickets[0]
  assert.equal(split.is_split, true)
  assert.equal(split.batch_count, 2)
  assert.equal(split.pieces, 47)                       // 件数合计
  assert.equal(split.arrival_time, '2026-11-13 08:10')  // 还有预计批次时取最晚的已知落地
  assert.equal(split.arrival_kind, '预计')
  assert.equal(split.actual_arrival, '2026-11-11 21:25')
  assert.equal(split.estimated_arrival, '2026-11-13 08:10')
  assert.equal(split.planned_arrival, '')
  assert.equal(split.flight_no, 'CX001、CX002')
  assert.equal(split.origin, 'HKG')
  assert.equal(split.destination, 'JFK')
  assert.equal(split.departure_time, '2026-11-11 08:00')
  assert.equal(split.last_checked_at, '2026-11-13 15:00:00')
  assert.equal(split.ok, true)
  assert.equal(split.last_error, '')
  assert.match(split.awb_hint, /CX001 HKG→PVG 实际 2026-11-11 21:25/)

  const single = tickets[1]
  assert.equal(single.is_split, false)
  assert.equal(single.batch_count, 1)
  assert.equal(single.arrival_kind, '实际')
  assert.equal(single.arrival_time, '2026-11-20 10:00')
  assert.equal(single.actual_arrival, '2026-11-20 10:00')

  const failed = tickets[2]
  assert.equal(failed.ok, false)
  assert.equal(failed.last_error, '未找到该提单的航司规则')
  assert.equal(failed.batch_count, 0)
  assert.equal(failed.pieces, null)
  assert.equal(failed.arrival_time, '')
})

test('groupQueryRows 区分「航司暂无数据」与真正的查询失败', () => {
  const rows = [
    // 东航这类：站点明确说没有这票 → 暂无数据，不是故障
    { awb: '112-96045143', ok: false, no_data: true,
      error: '东航未查询到运单 112-96045143 的追踪信息（请核对单号，或稍后重试）' },
    // 超时/风控 → 真正的异常
    { awb: '112-96045154', ok: false, error: '查询超时（120 秒），请稍后重试' },
    // 一票里一部分成功、一部分是「暂无数据」：仍然按异常（不能掩盖另一批的失败）
    queryRecord({ awb: '160-19553936', batch_label: '1/2', pieces: 41,
      arrival_time: '2026-11-11 21:25', arrival_kind: '实际' }),
    { awb: '160-19553936', ok: false, no_data: true, error: '未查询到第 2 批' },
  ]
  const tickets = groupQueryRows(rows)
  const byAWB = new Map(tickets.map((item) => [item.awb, item]))

  const noData = byAWB.get('112-96045143')
  assert.equal(noData.ok, false)
  assert.equal(noData.last_error_kind, 'no_data')
  assert.match(noData.last_error, /未查询到运单/)

  const broken = byAWB.get('112-96045154')
  assert.equal(broken.ok, false)
  assert.equal(broken.last_error_kind, 'error')

  const partial = byAWB.get('160-19553936')
  assert.equal(partial.ok, false)
  assert.equal(partial.last_error_kind, 'error')  // 有成功的批次，不能算「暂无数据」

  // 成功的票没有失败性质
  const okTicket = groupQueryRows([queryRecord({ awb: '888-12345678' })])[0]
  assert.equal(okTicket.last_error_kind, '')
})

test('groupQueryRows 部分批次失败：结果算异常，落地仍取成功批次', () => {
  const rows = [
    queryRecord({ awb: '777-87654321', airline_name: '示例货运', status: '运输中',
      flight_no: 'S7496', origin: 'FRA', destination: 'JFK',
      arrival_time: '2026-11-15 18:00', arrival_kind: '预计' }),
    { awb: '777-87654321', ok: false, error: '批次 2 查询超时' },
  ]
  const [ticket] = groupQueryRows(rows)
  assert.equal(ticket.ok, false)                     // 有失败记录 → 结果异常
  assert.equal(ticket.last_error, '批次 2 查询超时')
  assert.equal(ticket.arrival_time, '2026-11-15 18:00')  // 成功批次的时间仍保留
  assert.equal(ticket.arrival_kind, '预计')
  assert.equal(ticket.batch_count, 1)
})

test('groupQueryRows 全部批次实际落地时最新落地取最晚的实际时间', () => {
  const rows = [
    queryRecord({ awb: '111-00000001', batch_label: '1/2', pieces: 5,
      arrival_time: '2026-11-11 10:00', arrival_kind: '实际' }),
    queryRecord({ awb: '111-00000001', batch_label: '2/2', pieces: 7,
      arrival_time: '2026-11-12 09:00', arrival_kind: '实际' }),
  ]
  const [ticket] = groupQueryRows(rows)
  assert.equal(ticket.arrival_kind, '实际')
  assert.equal(ticket.arrival_time, '2026-11-12 09:00')
  assert.equal(ticket.actual_arrival, '2026-11-12 09:00')
  assert.equal(ticket.is_split, true)
})

test('groupQueryRows 多记录但没有批次号时不算分批，空输入返回空数组', () => {
  const rows = [
    queryRecord({ awb: '222-00000002', flight_no: 'AB1', arrival_time: '2026-11-11 10:00', arrival_kind: '预计' }),
    queryRecord({ awb: '222-00000002', flight_no: 'AB2', arrival_time: '2026-11-12 10:00', arrival_kind: '预计' }),
  ]
  const [ticket] = groupQueryRows(rows)
  assert.equal(ticket.batch_count, 2)
  assert.equal(ticket.is_split, false)   // 没有批次号 → 工作台口径是「多记录」
  assert.equal(ticket.flight_no, 'AB1、AB2')

  assert.deepEqual(groupQueryRows([]), [])
  assert.deepEqual(groupQueryRows(undefined), [])
  assert.deepEqual(groupQueryRows([null, { awb: '' }]), [])
})

/* ---------------------------------------------------------------- 航班明细列 */

test('flightInfo 工作台按批次汇总航班四列，口径与后端导出一致', () => {
  const shipment = {
    awb: '160-19553936',
    batches: [
      {
        flight_no: 'CX001', origin: 'HKG', destination: 'PVG',
        departure_time: '2026-11-11 08:00', arrival_time: '2026-11-11 21:25',
        arrival_kind: '实际', ok: true,
      },
      {
        flight_no: 'CX002', origin: 'PVG', destination: 'JFK',
        departure_time: '2026-11-12 02:00', arrival_time: '2026-11-13 08:10',
        arrival_kind: '预计', ok: true,
      },
      // 同一航班重复出现只算一次；失败批次对起飞站/目的站没有贡献
      { flight_no: 'CX001', origin: '', destination: '', ok: false },
    ],
  }

  const info = flightInfo(shipment)
  assert.equal(info.flight_no, 'CX001、CX002')          // 按批次顺序去重
  assert.equal(info.origin, 'HKG')                      // 第一趟有航站的批次
  assert.equal(info.destination, 'JFK')                 // 最后一趟有航站的批次
  assert.equal(info.departure_time, '2026-11-11 08:00')  // 第一趟起飞时间
  assert.match(info.hint, /CX001 HKG→PVG 实际 2026-11-11 21:25/)
  assert.match(info.hint, /CX002 PVG→JFK 预计 2026-11-13 08:10/)
})

test('flightInfo 实时查询直接用每票汇总字段，空值不会报错', () => {
  const ticket = {
    flight_no: 'D8123', origin: 'PVG', destination: 'FRA',
    departure_time: '2026-11-20 08:00', awb_hint: 'D8123 PVG→FRA 实际 2026-11-20 10:00',
  }
  assert.deepEqual(flightInfo(ticket), {
    flight_no: 'D8123', origin: 'PVG', destination: 'FRA',
    departure_time: '2026-11-20 08:00', hint: 'D8123 PVG→FRA 实际 2026-11-20 10:00',
  })

  // 查不到任何航班的票：四列都留空，由单元格显示「—」
  assert.deepEqual(flightInfo({ flight_no: '', origin: null, destination: undefined }), {
    flight_no: '', origin: '', destination: '', departure_time: '', hint: '',
  })
  assert.deepEqual(flightInfo(null), {
    flight_no: '', origin: '', destination: '', departure_time: '', hint: '',
  })
  assert.equal(flightInfo({ batches: [] }).flight_no, '')
})