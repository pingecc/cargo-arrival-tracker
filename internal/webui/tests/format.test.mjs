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
  maskURL,
  notificationLine,
  notificationStatus,
  pageCount,
  pagerSummary,
  parseAWBs,
  pieces,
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
  assert.equal(FILTERS.length, 6)
  assert.equal(filterLabel('all'), '全部')
  assert.equal(filterLabel('paused'), '已暂停')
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
})