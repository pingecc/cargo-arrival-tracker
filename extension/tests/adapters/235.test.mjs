import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

// 235-99368544 的真实「Status History」表格（internal/adapters/turkish_test.go
// 的 turkishRealRows，2026-11-20 抓取）。列顺序：
// Status / Description / Station / Flight no / Planned pieces+weight /
// Actual pieces+weight / Actual time / ETA / ETD
const REAL_ROWS = [
  ['BKD', 'Shipment Booked', 'CAN', 'TK6577', '6 / 171 kg', '- / - kg', '14.11.2026 07:00', '13.11.2026 11:45', '13.11.2026 05:05'],
  ['BKD', 'Shipment Booked', 'IST', 'TK0287', '6 / 171 kg', '- / - kg', '14.11.2026 07:00', '14.11.2026 21:00', '14.11.2026 18:05'],
  ['RCS', 'Shipment Accepted', 'CAN', '', '6 / 171 kg', '6 / 171 kg', '12.11.2026 22:11', '', ''],
  ['DEP', 'Shipment Departed', 'CAN', 'TK6577', '6 / 171 kg', '6 / 171 kg', '13.11.2026 15:01', '13.11.2026 11:45', '13.11.2026 05:05'],
  ['RCF', 'Shipment Received From Flight', 'IST', 'TK6577', '6 / 171 kg', '6 / 171 kg', '14.11.2026 05:28', '13.11.2026 11:45', '13.11.2026 05:05'],
  ['DEP', 'Shipment Departed', 'IST', 'TK0287', '6 / 171 kg', '6 / 171 kg', '14.11.2026 18:29', '14.11.2026 21:00', '14.11.2026 18:05'],
  ['ARR', 'Shipment Arrived', 'YYZ', 'TK0287', '6 / 171 kg', '6 / 171 kg', '14.11.2026 22:01', '14.11.2026 21:00', '14.11.2026 18:05'],
  ['RCF', 'Shipment Received From Flight', 'YYZ', 'TK0287', '6 / 171 kg', '6 / 171 kg', '14.11.2026 22:01', '14.11.2026 21:00', '14.11.2026 18:05'],
  ['NFD', 'Shipment Notified For Delivery', 'YYZ', '', '6 / 171 kg', '6 / 171 kg', '14.11.2026 22:01', '', ''],
  ['DLV', 'Shipment Delivered', 'YYZ', '', '6 / 171 kg', '6 / 171 kg', '15.11.2026 12:21', '', ''],
];

test('土耳其 235：真实运单 235-99368544 的落地口径', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const records = parse({ rows: REAL_ROWS }, NOW);
  assert.equal(records.length, 1);

  const record = records[0];
  assert.equal(record.flight_no, 'TK6577/TK0287');
  assert.equal(record.origin, 'CAN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-11-13 15:01'); // 第一段实际起飞
  assert.equal(record.arrival_time, '2026-11-14 22:01'); // 到港实际，不是交付时间
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已交付');
  assert.equal(record.pieces, 6);
  // 整票一行：页面没有分批依据，不谎报分批。
  assert.equal(record.batch_label, null);
  // 插件契约（README §3）：milestones 只给 112 / 784，其余不返回。
  assert.equal(record.milestones, undefined);
});

test('土耳其 235：没有实际时间时回退 ETA / ETD', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const rows = [
    ['RCS', 'Shipment Accepted', 'CAN', '', '6 / 171 kg', '6 / 171 kg', '12.11.2026 22:11', '', ''],
    ['DEP', 'Shipment Departed', 'CAN', 'TK6577', '', '', '', '13.11.2026 11:45', '13.11.2026 05:05'],
    ['ARR', 'Shipment Arrived', 'IST', 'TK6577', '', '', '', '13.11.2026 11:45', '13.11.2026 05:05'],
  ];
  const [record] = parse({ rows }, NOW);
  assert.equal(record.arrival_time, '2026-11-13 11:45');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.departure_time, '2026-11-13 05:05');
  assert.equal(record.destination, 'IST');
});

test('土耳其 235：在途票用最深一段的 ETA 兜底落地时间', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const rows = [
    ['RCS', 'Shipment Accepted', 'CAN', '', '6 / 171 kg', '6 / 171 kg', '12.11.2026 22:11', '', ''],
    ['DEP', 'Shipment Departed', 'CAN', 'TK6577', '', '', '13.11.2026 15:01', '13.11.2026 11:45', '13.11.2026 05:05'],
  ];
  const [record] = parse({ rows }, NOW);
  assert.equal(record.arrival_time, '2026-11-13 11:45');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.origin, 'CAN');
  assert.equal(record.destination, 'CAN'); // 没有 ARR/RCF，只能用最深一段 ETA 的站
});

test('土耳其 235：状态描述转中文（Go 的 turkishStatusFromDescription）', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const cases = {
    'Shipment Delivered': '已交付',
    'Shipment Notified For Delivery': '已通知提货',
    'Shipment Arrived': '已落地',
    'Shipment Received From Flight': '已到港',
    'Shipment Departed': '已起飞',
    'Shipment Accepted': '已收货',
    'Shipment Booked': '已订舱',
  };
  for (const [description, expected] of Object.entries(cases)) {
    const rows = [['', description, 'CAN', 'TK0001', '', '6 / 171 kg', '12.11.2026 22:11', '', '']];
    const [record] = parse({ rows }, NOW);
    assert.equal(record.status, expected, `描述 ${description}`);
  }
});

test('土耳其 235：两种时间写法都能归一', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const [record] = parse({
    rows: [['DEP', 'Shipment Departed', 'CAN', 'TK6577', '', '6 / 171 kg', '15 Nov 2026 12:21', '', '']],
  }, NOW);
  assert.equal(record.departure_time, '2026-11-15 12:21');
  assert.equal(record.arrival_time, null);
});

test('土耳其 235：件数从概览「N piece(s)」兜底', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const [record] = parse({
    rows: [['RCS', 'Shipment Accepted', 'CAN', '', '', '', '12.11.2026 22:11', '', '']],
    summary: { pieces: '6 piece(s)' },
  }, NOW);
  assert.equal(record.pieces, 6);
});

test('土耳其 235：接口 shipmentTrackings 响应（字段名待联调确认）', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  const payload = {
    shipmentTrackings: [{
      pieces: 6,
      actualStatus: 'Delivered',
      actualStatusStation: 'YYZ',
      ata: '2026-11-14 22:01',
      trackingHistoryDetails: [
        {
          statusCode: 'DEP',
          statusDescription: 'Shipment Departed',
          stationCode: 'CAN',
          flightNumber: 'TK6577',
          actualTime: '13.11.2026 15:01',
          etd: '13.11.2026 05:05',
        },
        {
          statusCode: 'ARR',
          statusDescription: 'Shipment Arrived',
          stationCode: 'YYZ',
          flightNumber: 'TK0287',
          actualTime: '14.11.2026 22:01',
          eta: '14.11.2026 21:00',
        },
      ],
    }],
  };
  const [record] = parse(payload, NOW);
  assert.equal(record.flight_no, 'TK6577/TK0287');
  assert.equal(record.origin, 'CAN'); // 没有 RCS 行时取第一条事件所在站
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-11-13 15:01');
  assert.equal(record.arrival_time, '2026-11-14 22:01');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.pieces, 6);
});

test('土耳其 235：注册信息与 catalog 一致', async () => {
  const meta = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  assert.equal(meta.code, '235');
  assert.equal(meta.name, '土耳其航空货运 Turkish Cargo');
  assert.equal(meta.page, 'https://www.turkishcargo.com/en/cargo-tracking');
  assert.equal(meta.timeout, 150000);
  assert.equal(typeof meta.run, 'function');
  assert.equal(typeof meta.parse, 'function');
});

test('土耳其 235：空报文 / 查无此单返回空数组', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/235-turkish.js', '235');
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse({ rows: [] }, NOW), []);
  assert.deepEqual(parse({ notFound: true }, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});