// 071 埃塞俄比亚航空货运：用真实页面结构（071-63166121）验证解析口径。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-12-02T12:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/071-ethiopian.js', '071');

const DATA = {
  summary: { origin: 'ICN', destination: 'YYZ', pieces: 121 },
  legs: [
    { flightNo: 'ET3673', origin: 'ICN', destination: 'HKG', date: '2026-11-26', status: 'Delivered' },
    { flightNo: 'ET3685', origin: 'HKG', destination: 'ADD', date: '2026-11-26', status: 'Delivered' },
    { flightNo: 'ET552', origin: 'ADD', destination: 'YYZ', date: '2026-12-01', status: 'Delivered' },
  ],
  events: [
    { name: 'Consignee/Agent notified of arrival', from: 'ADD', to: 'YYZ', at: '2026-12-01 09:51' },
    { name: 'Received From Flight', from: 'ADD', to: 'YYZ', at: '2026-12-01 09:02' },
    { name: 'Departed on Flight', from: 'ICN', to: 'HKG', at: '2026-11-26 09:41' },
  ],
};

test('071：整票一条记录，起飞取首段、落地取目的站实际到达', () => {
  const records = parse(DATA, NOW);
  assert.equal(records.length, 1);

  const [record] = records;
  assert.equal(record.flight_no, 'ET3673/ET3685/ET552');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-11-26 09:41');
  assert.equal(record.arrival_time, '2026-12-01 09:02');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.pieces, 121);
  assert.equal(record.status, '已交付');
});

test('071：没有实际到达事件时退回航班日期并按计划口径', () => {
  const data = { ...DATA, events: [] };
  const [record] = parse(data, NOW);
  assert.equal(record.arrival_time, '2026-12-01');
  assert.equal(record.arrival_kind, '计划');
});

test('071：没有航段与事件时返回空', () => {
  assert.deepEqual(parse({}, NOW), []);
});