import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

// 086-60419166 实测样本（internal/adapters/airnz_test.go，2026-11-20，HKG→AKL→YVR，
// 34 件 / 734 kg）。lines 为两段 Recorded history 合并后的行序列（页面默认 Newest）。
const LINES_SEG_1 = [
  'Track & trace',
  'Enter your air waybill(5 AWB max, use "," to separate each AWB number)',
  '086-60419166',
  'HKG – YVR',
  '34 pcs',
  '734 kg',
  'Booking information',
  'HKG-AKL',
  'AKL-YVR',
  'Recorded history',
  'Arrived at Destination',
  '•',
  '34 Pcs 734.00 kg Consignment arrived on flight NZ0080 at AKL',
  'AKL•14 Nov 2026•09:41',
  'Departed',
  '•',
  '34 Pcs 734.00 kg Consignment departed on flight NZ0080',
  'HKG•13 Nov 2026•17:52',
  'Assigned to flight',
  '•',
  '34 Pcs 734.00 kg Consignment manifested on flight NZ0080',
  'HKG•13 Nov 2026•18:13',
  'Accepted',
  '•',
  '34 Pcs 734.00 kg Consignment received from shipper',
  'HKG•13 Nov 2026•04:33',
];

const LINES_SEG_2 = [
  'Collected',
  '•',
  '34 Pcs 734.00 kg Consignment delivered at YVR',
  'YVR•15 Nov 2026•16:48',
  'Ready for collection',
  '•',
  '34 Pcs 734.00 kg Consignment arrival notification sent',
  'YVR•14 Nov 2026•17:58',
  'Arrived at Destination',
  '•',
  '34 Pcs 734.00 kg Consignment arrived on flight NZ0024 at YVR',
  'YVR•14 Nov 2026•12:29',
  'Departed',
  '•',
  '34 Pcs 734.00 kg Consignment departed on flight NZ0024',
  'AKL•14 Nov 2026•20:25',
  'Assigned to flight',
  '•',
  '34 Pcs 734.00 kg Consignment manifested on flight NZ0024',
  'AKL•14 Nov 2026•19:01',
];

// From / To / Flight / Status / SchedDep / SchedArr / Pcs / Weight
const BOOKINGS = [
  ['HKG', 'AKL', 'NZ0080', 'Confirmed', '13 Nov 2026•17:50', '14 Nov 2026•09:45', '34', '734.00 kg'],
  ['AKL', 'YVR', 'NZ0024', 'Confirmed', '14 Nov 2026•20:30', '14 Nov 2026•13:30', '34', '734.00 kg'],
];

test('新西兰 086：两段合并后落地 YVR、状态取最新事件', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  const [record] = parse({ bookings: BOOKINGS, lines: [...LINES_SEG_1, ...LINES_SEG_2] }, NOW);

  assert.equal(record.flight_no, 'NZ0080/NZ0024');
  assert.equal(record.origin, 'HKG');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.departure_time, '2026-11-13 17:52'); // 最早的 Departed
  assert.equal(record.arrival_time, '2026-11-14 12:29'); // 最晚的 Arrived（不是提货时间）
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已提货');
  assert.equal(record.pieces, 34);
  assert.equal(record.batch_label, null);
  // 插件契约（README §3）：milestones 只给 112 / 784。
  assert.equal(record.milestones, undefined);
});

test('新西兰 086：只展开第一段时落地仍是 AKL', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  const [record] = parse({ bookings: BOOKINGS, lines: LINES_SEG_1 }, NOW);
  assert.equal(record.arrival_time, '2026-11-14 09:41');
  assert.equal(record.destination, 'AKL');
  assert.equal(record.status, '已落地');
});

test('新西兰 086：没有事件时用 booking 末段计划到达兜底', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  const [record] = parse({ bookings: BOOKINGS }, NOW);
  assert.equal(record.arrival_time, '2026-11-14 13:30');
  assert.equal(record.arrival_kind, '计划');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.pieces, 34);
});

test('新西兰 086：只有页面文本时用汇总行 HKG – YVR / 34 pcs 兜底', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  const [record] = parse({ lines: LINES_SEG_1 }, NOW);
  assert.equal(record.origin, 'HKG');
  assert.equal(record.pieces, 34);
  assert.equal(record.flight_no, null); // 没有 Booking information 表就没有航班号
  assert.equal(record.arrival_time, '2026-11-14 09:41');
});

test('新西兰 086：重复事件去重后不影响口径', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  const duplicated = [...LINES_SEG_1, ...LINES_SEG_1];
  const [record] = parse({ bookings: BOOKINGS, lines: duplicated }, NOW);
  assert.equal(record.arrival_time, '2026-11-14 09:41');
  assert.equal(record.departure_time, '2026-11-13 17:52');
});

test('新西兰 086：注册信息与 catalog 一致', async () => {
  const meta = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  assert.equal(meta.code, '086');
  assert.equal(meta.name, '新西兰航空货运 Air New Zealand Cargo');
  assert.equal(meta.page, 'https://www.airnewzealandcargo.com/self-service/track-and-trace');
  assert.equal(meta.timeout, 120000);
  assert.equal(typeof meta.run, 'function');
  assert.equal(typeof meta.parse, 'function');
});

test('新西兰 086：空报文返回空数组', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/086-airnz.js', '086');
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse({ bookings: [], lines: [] }, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});