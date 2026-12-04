import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const { parse } = await loadAdapter('../../src/page/airlines/838-westjet.js', '838');

const NOW = new Date('2026-01-01T00:00:00');

const LABELS = { lblAWBNo: '838-30387674', lblOrigin: 'ICN', lblDestination: 'YYZ', lblPcs: '127 P' };

// 计划段表头（Status=Booked）与实际段表头（Milestone=Arrived）。
const BOOKED_HEADER = ['Status', 'Station', 'Dest', 'Pcs', 'Weight', 'Flight#', 'Event Date-Time'];
const MILESTONE_HEADER = [
  'Station', 'Milestone', 'Pcs', 'Weight', 'Flight#',
  'Flight DateTime (LT)', 'Event DateTime(LT)', 'Org', 'Dest', 'ULD',
];

test('838 WestJet：在途，落地取计划段末段（计划）', () => {
  const records = parse({
    text: 'Tracking',
    hasGrid: true,
    labels: LABELS,
    rows: [
      BOOKED_HEADER,
      ['Booked', 'ICN', 'NRT', '127', '983.00 Kgs', 'WE503 ICN -NRT', '10/28/2026 07:33'],
      ['Booked', 'NRT', 'YYC', '127', '983.00 Kgs',
        'WS081 NRT 11/11/2026 18:30-YYC 11/11/2026 12:35', '10/28/2026 07:33'],
      ['Booked', 'YYC', 'YYZ', '127', '983.00 Kgs',
        'WS620 YYC 11/13/2026 00:05-YYZ 11/13/2026 05:00', '10/28/2026 07:33'],
      MILESTONE_HEADER,
      // 只在中转站 YYC 落地，目的站 YYZ 还没到。
      ['YYC', 'Arrived', '17', '134.00 Kgs', 'WS081',
        '11/11/2026 12:35', '11/11/2026 17:16', 'NRT', 'YYC', 'PMC30247WS'],
    ],
  }, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'WE503/WS081/WS620');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.pieces, 127);
  assert.equal(record.departure_time, '2026-11-11 18:30');
  assert.equal(record.arrival_time, '2026-11-13 05:00');
  assert.equal(record.arrival_kind, '计划');
  assert.equal(record.status, '运输中');
  assert.equal(record.batch_label, null);
});

test('838 WestJet：目的站已落地取实际到达', () => {
  const records = parse({
    text: 'Tracking',
    hasGrid: true,
    labels: { lblAWBNo: '838-30387674', lblOrigin: 'ICN', lblDestination: 'YYZ', lblPcs: '127 P' },
    rows: [
      BOOKED_HEADER,
      ['Booked', 'YYC', 'YYZ', '127', '983.00 Kgs',
        'WS620 YYC 11/13/2026 00:05-YYZ 11/13/2026 05:00', '10/28/2026 07:33'],
      MILESTONE_HEADER,
      ['YYZ', 'Arrived', '127', '983.00 Kgs', 'WS620',
        '11/13/2026 05:12', '11/13/2026 06:40', 'YYC', 'YYZ', 'PMC1'],
    ],
  }, NOW);
  const record = records[0];
  assert.equal(record.departure_time, '2026-11-13 00:05');
  assert.equal(record.arrival_time, '2026-11-13 05:12');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已落地');
});

test('838 WestJet：同一目的站多条 ULD 到达取最晚一条', () => {
  const records = parse({
    text: '',
    hasGrid: true,
    labels: LABELS,
    rows: [
      MILESTONE_HEADER,
      ['YYZ', 'Arrived', '60', '500.00 Kgs', 'WS620',
        '11/13/2026 05:12', '11/13/2026 06:40', 'YYC', 'YYZ', 'PMC1'],
      ['YYZ', 'Arrived', '67', '483.00 Kgs', 'WS620',
        '11/13/2026 07:20', '11/13/2026 08:05', 'YYC', 'YYZ', 'PMC2'],
    ],
  }, NOW);
  assert.equal(records[0].arrival_time, '2026-11-13 07:20');
  assert.equal(records[0].arrival_kind, '实际');
  assert.equal(records[0].status, '已落地');
  // 只有实际段、没有计划段时航班号取不到，但时间与状态仍可用。
  assert.equal(records[0].flight_no, null);
});

test('838 WestJet：只有计划段时状态为已预订', () => {
  const records = parse({
    text: '',
    hasGrid: true,
    labels: LABELS,
    rows: [
      BOOKED_HEADER,
      ['Booked', 'ICN', 'YYZ', '127', '983.00 Kgs',
        'WS081 ICN 11/11/2026 18:30-YYZ 11/11/2026 12:35', '10/28/2026 07:33'],
    ],
  }, NOW);
  assert.equal(records[0].status, '已预订');
  assert.equal(records[0].arrival_kind, '计划');
  assert.equal(records[0].arrival_time, '2026-11-11 12:35');
});

test('838 WestJet：No Records Found 抛 not-found', () => {
  assert.throws(
    () => parse({ text: 'No Records Found', hasGrid: false, labels: {}, rows: [] }, NOW),
    (error) => {
      assert.equal(error.name, 'ATError');
      assert.equal(error.code, 'not-found');
      assert.match(error.message, /No Records Found/);
      return true;
    },
  );
  // 表格在、但内容为空且页面明确说查不到时同样报 not-found。
  assert.throws(
    () => parse({ text: 'No Records Found', hasGrid: true, labels: {}, rows: [] }, NOW),
    /No Records Found/,
  );
});

test('838 WestJet：无数据返回空数组', () => {
  assert.deepEqual(parse({ text: '', hasGrid: false, labels: {}, rows: [] }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
  // 有表格但没有可识别的计划段 / 实际段。
  assert.deepEqual(parse({
    text: 'Tracking', hasGrid: true, labels: {}, rows: [['foo', 'bar']],
  }, NOW), []);
});