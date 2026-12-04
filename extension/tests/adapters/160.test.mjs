// 160 国泰货运解析单测。
//
// 夹具直接从 Go 版 internal/adapters/cathay_test.go 抄：
//   cathayRealShapeJSON     160-19553936 实测结构（bookingStatuses 里带 STD/ETD/ATD、STA/ETA/ATA）
//   cathaySplitShapeJSON    同一航段两条 bookingStatuses（分批）
//   cathayFallbackShapeJSON 站方改版后的结构回退（递归扫描航班段）
// 断言口径与 cathay_test.go 一一对应，避免插件与 Go 版算出不同的落地时间。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

// 国泰真实接口结构（160-19553936 实测）。
const cathayRealShapeJSON = `{
  "airlineCodeNbr": "160",
  "AWBNumber": "12345675",
  "pieces": 14,
  "isEmptyBooking": false,
  "bookingInfo": [
    {"from": "NKG", "to": "HKG", "totalPcs": 14, "isSplit": false,
     "bookingStatuses": [
       {"status": "Confirmed", "flight": "CX357/11NOV", "pieces": 14,
        "STD": "2026-11-11T14:15:00+08:00",
        "ETD": "2026-11-11T14:20:00+08:00",
        "ATD": "2026-11-11T14:38:00+08:00",
        "STA": "2026-11-11T17:10:00+08:00",
        "ETA": "2026-11-11T17:07:00+08:00",
        "ATA": "2026-11-11T17:08:00+08:00"}]},
    {"from": "HKG", "to": "YVR", "totalPcs": 14, "isSplit": false,
     "bookingStatuses": [
       {"status": "Confirmed", "flight": "CX838/11NOV", "pieces": 14,
        "STD": "2026-11-11T23:50:00+08:00",
        "ETD": "",
        "ATD": "2026-11-12T00:05:00+08:00",
        "STA": "2026-11-11T20:30:00-08:00",
        "ETA": "2026-11-11T20:10:00-08:00",
        "ATA": "2026-11-11T20:22:00-08:00"}]}
  ],
  "latestStatus": {"status": "Delivered", "items": []}
}`;

const cathaySplitShapeJSON = `{
  "airlineCodeNbr": "160",
  "AWBNumber": "12345675",
  "pieces": 47,
  "bookingInfo": [
    {"from": "HKG", "to": "YYZ", "totalPcs": 47, "isSplit": true,
     "bookingStatuses": [
       {"flight": "CX838/11NOV", "pieces": 41,
        "ATD": "2026-11-11T14:38:00+08:00", "ATA": "2026-11-12T09:19:00-05:00"},
       {"flight": "CX838/13NOV", "pieces": 6,
        "ATD": "2026-11-13T10:28:00+08:00", "ETA": "2026-11-13T09:18:00-05:00"}]}
  ],
  "latestStatus": {"status": "In Transit", "items": []}
}`;

const cathayFallbackShapeJSON = `{
  "data": {
    "awbNumber": "12345675",
    "milestones": [
      {"flightNo": "CX254", "origin": {"iata": "HKG"}, "destination": {"iata": "FRA"},
       "departureDateTime": "2026-11-13T01:20:00", "eta": "2026-11-13 06:55"}
    ]
  }
}`;

test('国泰 160：真实结构单批（实际 > 预计 > 计划）', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  const records = parse(JSON.parse(cathayRealShapeJSON), NOW);

  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.origin, 'NKG');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.departure_time, '2026-11-11 14:38'); // ATD
  assert.equal(record.arrival_time, '2026-11-11 20:22');   // ATA，保留当地时刻
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.flight_no, 'CX357/CX838');
  assert.equal(record.status, '已交付');
  assert.equal(record.batch_label, null);
  assert.equal(record.pieces, 14);
});

test('国泰 160：同一航段多条 bookingStatuses 即分批，每批一行', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  const records = parse(JSON.parse(cathaySplitShapeJSON), NOW);

  assert.equal(records.length, 2);
  const [first, second] = records;

  assert.equal(first.batch_label, '1/2');
  assert.equal(first.pieces, 41);
  assert.equal(first.arrival_time, '2026-11-12 09:19');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(first.flight_no, 'CX838');
  assert.equal(first.status, '运输中');

  assert.equal(second.batch_label, '2/2');
  assert.equal(second.pieces, 6);
  assert.equal(second.arrival_time, '2026-11-13 09:18');
  assert.equal(second.arrival_kind, '预计'); // 只有 ETA 没有 ATA
  assert.equal(second.flight_no, 'CX838');
  assert.equal(second.status, '运输中');
});

test('国泰 160：落地时间优先级 实际 > 预计 > 计划', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  const build = (status) => {
    const records = parse({
      bookingInfo: [{
        from: 'HKG',
        to: 'YVR',
        totalPcs: 1,
        bookingStatuses: [status],
      }],
    }, NOW);
    assert.equal(records.length, 1);
    return records[0];
  };

  const actual = build({
    flight: 'CX1/11NOV',
    ATD: '2026-11-11T10:00:00+08:00',
    ATA: '2026-11-11T20:00:00-08:00',
    ETA: '2026-11-11T20:30:00-08:00',
    STA: '2026-11-11T21:00:00-08:00',
  });
  assert.equal(actual.departure_time, '2026-11-11 10:00');
  assert.equal(actual.arrival_time, '2026-11-11 20:00');
  assert.equal(actual.arrival_kind, '实际');
  assert.equal(actual.batch_label, null);

  const estimated = build({
    flight: 'CX1/11NOV',
    ETA: '2026-11-11T20:30:00-08:00',
    STA: '2026-11-11T21:00:00-08:00',
  });
  assert.equal(estimated.arrival_time, '2026-11-11 20:30');
  assert.equal(estimated.arrival_kind, '预计');
  assert.equal(estimated.departure_time, null);

  const scheduled = build({ flight: 'CX1/11NOV', STA: '2026-11-11T21:00:00-08:00' });
  assert.equal(scheduled.arrival_time, '2026-11-11 21:00');
  assert.equal(scheduled.arrival_kind, '计划');
});

test('国泰 160：多段多批时起飞取首程、落地取末程', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  const records = parse({
    bookingInfo: [
      {
        from: 'NKG',
        to: 'HKG',
        totalPcs: 20,
        bookingStatuses: [
          { flight: 'CX357/11NOV', pieces: 12, ATD: '2026-11-11T14:38:00+08:00' },
          { flight: 'CX357/13NOV', pieces: 8, ATD: '2026-11-13T14:38:00+08:00' },
        ],
      },
      {
        from: 'HKG',
        to: 'YVR',
        totalPcs: 20,
        bookingStatuses: [
          { flight: 'CX838/11NOV', pieces: 12, ATA: '2026-11-11T20:22:00-08:00' },
          { flight: 'CX838/13NOV', pieces: 8, ETA: '2026-11-13T19:40:00-08:00' },
        ],
      },
    ],
  }, NOW);

  assert.equal(records.length, 2);
  assert.equal(records[0].flight_no, 'CX357/CX838');
  assert.equal(records[0].departure_time, '2026-11-11 14:38');
  assert.equal(records[0].arrival_time, '2026-11-11 20:22');
  assert.equal(records[0].pieces, 12);
  assert.equal(records[1].flight_no, 'CX357/CX838');
  assert.equal(records[1].departure_time, '2026-11-13 14:38');
  assert.equal(records[1].arrival_time, '2026-11-13 19:40');
  assert.equal(records[1].arrival_kind, '预计');
  assert.equal(records[1].pieces, 8);
});

test('国泰 160：空订舱 / 空对象 / 错误报文都不产出记录', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  assert.deepEqual(parse({ AWBNumber: '1', isEmptyBooking: true }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
  assert.deepEqual(parse({ error: { code: '5200', message: 'The AWB is already marked as USE' } }, NOW), []);
});

test('国泰 160：结构回退递归扫描航班段', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  const records = parse(JSON.parse(cathayFallbackShapeJSON), NOW);

  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.origin, 'HKG');
  assert.equal(record.destination, 'FRA');
  assert.equal(record.flight_no, 'CX254');
  assert.equal(record.departure_time, '2026-11-13 01:20');
  assert.equal(record.arrival_time, '2026-11-13 06:55');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.pieces, null);
  assert.equal(record.batch_label, null);
});

test('国泰 160：状态中文映射（含 In progress）', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  const cases = [
    ['In progress', '运输中'],
    ['In Transit', '运输中'],
    ['Arrived', '已落地'],
    ['Delivered to consignee/agent', '已交付收货人'],
    ['Freight on hand', '货站待运'],
    ['Not yet departed', '待起飞'],
    ['Something new', 'Something new'],
  ];
  for (const [status, expected] of cases) {
    const records = parse({
      latestStatus: { status, items: [] },
      bookingInfo: [{ from: 'HKG', to: 'YVR', bookingStatuses: [{ flight: 'CX1/11NOV', STA: '2026-11-11T21:00:00' }] }],
    }, NOW);
    assert.equal(records[0].status, expected, `${status} 应映射为 ${expected}`);
  }
});

test('国泰 160：页面提取出的行也能解析（接口拿不到时的回退）', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');

  const single = parse([{
    flight: 'CX357',
    origin: 'NKG',
    destination: 'HKG',
    departure: '2026-11-11T14:38:00+08:00',
    arrival: '2026-11-11T17:08:00+08:00',
    status: 'Arrived',
    pieces: '14 pcs',
  }], NOW);
  assert.equal(single.length, 1);
  assert.equal(single[0].flight_no, 'CX357');
  assert.equal(single[0].origin, 'NKG');
  assert.equal(single[0].destination, 'HKG');
  assert.equal(single[0].departure_time, '2026-11-11 14:38');
  assert.equal(single[0].arrival_time, '2026-11-11 17:08');
  assert.equal(single[0].arrival_kind, '实际');
  assert.equal(single[0].status, '已落地'); // 页面英文状态也走同一张中文映射表
  assert.equal(single[0].pieces, 14);

  // 首尾相接的两行视为同一票的多程，合成一条（起飞取首程、落地取末程）
  const chained = parse({ rows: [
    { flight: 'CX357', origin: 'NKG', destination: 'HKG', departure: '2026-11-11 14:38', arrival: '2026-11-11 17:08' },
    { flight: 'CX838', origin: 'HKG', destination: 'YVR', departure: '2026-11-11 23:50', arrival: '2026-11-11 20:22' },
  ] }, NOW);
  assert.equal(chained.length, 1);
  assert.equal(chained[0].flight_no, 'CX357/CX838');
  assert.equal(chained[0].origin, 'NKG');
  assert.equal(chained[0].destination, 'YVR');
  assert.equal(chained[0].departure_time, '2026-11-11 14:38');
  assert.equal(chained[0].arrival_time, '2026-11-11 20:22');

  // 没有可识别的时间就不硬造记录
  assert.deepEqual(parse([{ flight: 'CX357' }], NOW), []);
  assert.deepEqual(parse({ rows: [] }, NOW), []);
});

test('国泰 160：适配器注册了 160 与必填字段', async () => {
  const meta = await loadAdapter('../../src/page/airlines/160-cathay.js', '160');
  assert.equal(meta.code, '160');
  assert.equal(meta.name, '国泰货运 Cathay Cargo');
  assert.equal(meta.page, 'https://www.cathaycargo.com/en-us/track-and-trace.html');
  assert.equal(meta.timeout, 120000);
  assert.equal(typeof meta.parse, 'function');
  assert.equal(typeof meta.run, 'function');
});