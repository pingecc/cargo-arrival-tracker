import test from 'node:test';
import assert from 'node:assert/strict';

import '../src/shared/time.js';

const { normalizeTime, normalizeTimeText, cleanText } = globalThis.__AT_SHARED.time;

const fixedNow = new Date(2026, 0, 1, 0, 0, 0);

// 与 Go 版 internal/timestr/timestr_test.go 的 TestNormalizeFormats 对齐
test('常见时间写法', () => {
  const cases = [
    ['2026-11-13 14:05', '2026-11-13 14:05'],
    ['2026/11/13 14:05', '2026-11-13 14:05'],
    ['13/11/2026 14:05', '2026-11-13 14:05'],
    ['13NOV2026 14:05', '2026-11-13 14:05'],
    ['13 NOV 2026 14:05', '2026-11-13 14:05'],
    ['2026年11月13日 14:05', '2026-11-13 14:05'],
    ['2026-11-13T14:05:00+08:00', '2026-11-13 14:05'],
    ['2026-11-13T14:05:00Z', '2026-11-13 14:05'],
    ['202611131405', '2026-11-13 14:05'],
    ['13-11-2026 15:06:00', '2026-11-13 15:06'],
    ['14-11-2026 10:47', '2026-11-14 10:47'],
  ];
  for (const [raw, expected] of cases) {
    const result = normalizeTime(raw, [], fixedNow);
    assert.equal(result.display, expected, `normalize(${raw})`);
    assert.ok(result.date, `normalize(${raw}) 应该解析成功`);
  }
});

test('只有时间按今天补日期', () => {
  const now = new Date(2026, 10, 13, 9, 0, 0);
  const result = normalizeTime('14:05', [], now);
  assert.equal(result.display, '2026-11-13 14:05');
  assert.ok(result.date);
});

test('无年份写法补当年', () => {
  const now = new Date(2026, 10, 1, 0, 0, 0);
  assert.equal(normalizeTimeText('13NOV 14:05', [], now), '2026-11-13 14:05');
});

test('无法识别时返回原文且不解析', () => {
  const result = normalizeTime('待定', [], fixedNow);
  assert.equal(result.display, '待定');
  assert.equal(result.date, null);
});

test('带 UTC 后缀', () => {
  assert.equal(normalizeTimeText('13NOV2026 14:05 UTC', [], fixedNow), '2026-11-13 14:05');
});

test('凌晨 12 点与中午 12 点的 12 小时制', () => {
  assert.equal(normalizeTimeText('11/13/2026 12:30 AM', [], fixedNow), '2026-11-13 00:30');
  assert.equal(normalizeTimeText('11/13/2026 12:30 PM', [], fixedNow), '2026-11-13 12:30');
  assert.equal(normalizeTimeText('11/13/2026 3:04 PM', [], fixedNow), '2026-11-13 15:04');
});

test('非法日期不解析', () => {
  assert.equal(normalizeTime('2026-02-30 10:00', [], fixedNow).date, null);
  assert.equal(normalizeTime('13/13/2026 10:00', [], fixedNow).date, null);
});

test('以时间为首的写法（PAL: 15:04 02 Jan 06 / 15:04 02 Jan 2006）', () => {
  const layouts = ['15:04 02 Jan 06', '15:04 02 Jan 2006'];
  assert.equal(normalizeTimeText('20:30 28 Oct 26', layouts, fixedNow), '2026-10-28 20:30');
  assert.equal(normalizeTimeText('20:30 28 Oct 2026', layouts, fixedNow), '2026-10-28 20:30');
});

test('两字母年份与日期-only 的额外格式', () => {
  const layouts = ['02 Jan 06 15:04', '02 Jan 2006', '02-Jan-2006 15:04'];
  assert.equal(normalizeTimeText('28 Oct 26 20:30', layouts, fixedNow), '2026-10-28 20:30');
  assert.equal(normalizeTimeText('28 Oct 2026 20:30', layouts, fixedNow), '2026-10-28 20:30');
  assert.equal(normalizeTimeText('20-Nov-2026 14:42', layouts, fixedNow), '2026-11-20 14:42');
  assert.equal(normalizeTimeText('28 Oct 2026', layouts, fixedNow), '2026-10-28 00:00');
});

test('无年份的额外格式按半年规则顺延', () => {
  const layouts = ['02 Jan 15:04'];
  const now = new Date(2026, 11, 20, 0, 0, 0); // 12 月 20 日
  // 1 月 5 日已过去 11 个月 -> 视为明年
  assert.equal(normalizeTimeText('05 Jan 10:00', layouts, now), '2027-01-05 10:00');
});

test('cleanText 折叠空白', () => {
  assert.equal(cleanText('  13  NOV\t 2026  '), '13 NOV 2026');
});