import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

// 夹具来自 Go 版 internal/adapters/ceair_csair_test.go 的 csairSplitResultHTML /
// csairResultHTML（真实结果表 784-85834906 的节选），只把 HTML 换成了「行数组」。
// 结果表固定 6 列：Local Time | City | FlightNo | Goods Status | Piece | Weight。

const NOW = new Date('2026-01-01T00:00:00');

// 整票 81 件，分 75（CZ487）+ 6（CZ485）两批；「Cargo has been received 81/1524」
// 是整票合计行，只作为里程碑保留，不单独成批。
const SPLIT_ROWS = [
  ['2026-11-15 07:28:00', 'PUDONG', '', 'Air Waybill has been received.', '', ''],
  ['2026-11-15 07:28:00', 'PUDONG', '', 'Cargo has been received.', '81', '1524'],
  ['2026-11-15 15:54:54', 'PUDONG', 'CZ487', 'Cargo has been loaded.', '75', '1298'],
  ['2026-11-15 15:54:54', 'PUDONG', 'CZ487', 'Flight has taken off.', '', ''],
  ['2026-11-15 19:56:00', 'TORONTO PE', '', 'Air Waybill has been received.', '', ''],
  ['2026-11-15 19:56:00', 'TORONTO PE', '', 'Cargo has been received.', '75', '1298'],
  ['2026-11-17 15:43:00', 'PUDONG', 'CZ485', 'Flight has taken off.', '', ''],
  ['2026-11-17 15:53:37', 'PUDONG', 'CZ485', 'Cargo has been loaded.', '6', '226'],
  ['2026-11-17 17:39:00', 'TORONTO PE', 'CZ485', 'Flight has arrived.', '', ''],
  ['2026-11-17 18:38:00', 'TORONTO PE', '', 'Cargo has been received.', '6', '226'],
  ['2026-11-17 22:38:00', 'TORONTO PE', '', 'Delivery notification has been issued.', '', ''],
  ['2026-11-18 07:34:00', 'TORONTO PE', '', 'Cargo has been picked up by PUROLATOR INC', '75', '1298'],
  ['2026-11-18 07:35:00', 'TORONTO PE', '', 'Cargo has been picked up by PUROLATOR INC', '6', '226'],
];

// 单批（同一个件数 45）：整票一行，不谎报分批。
const SINGLE_ROWS = [
  { time: '2026-11-15 14:20', station: 'Chongqing', flight: 'CK621', event: 'Departed', pieces: 45, weight: '850' },
  { time: '2026-11-16 04:50', station: 'Toronto', flight: 'CK621', event: 'Flight has arrived', pieces: 45, weight: '850' },
  { time: '2026-11-16 07:50', station: 'Toronto', flight: '', event: 'Picked up by consignee', pieces: 45, weight: '850' },
];

const adapter = await loadAdapter('../../src/page/airlines/784-csair.js', '784');

test('南航 784：按 Piece 列分批（合计行不单独成批）', () => {
  const records = adapter.parse(SPLIT_ROWS, NOW);
  assert.equal(records.length, 2);

  const [first, second] = records;
  assert.equal(first.batch_label, '1/2');
  assert.equal(first.flight_no, 'CZ487');
  assert.equal(first.origin, 'PUDONG');
  assert.equal(first.destination, 'TORONTO PE');
  assert.equal(first.departure_time, '2026-11-15 15:54');
  assert.equal(first.arrival_time, '2026-11-15 19:56');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(first.status, '已交付');
  assert.equal(first.pieces, 75, '不能取整票合计 81');
  assert.equal(first.milestones.length, 7);

  assert.equal(second.batch_label, '2/2');
  assert.equal(second.flight_no, 'CZ485');
  assert.equal(second.departure_time, '2026-11-17 15:43');
  assert.equal(second.arrival_time, '2026-11-17 17:39');
  assert.equal(second.arrival_kind, '实际');
  assert.equal(second.pieces, 6);
  assert.equal(second.milestones.length, 6);

  assert.equal(first.pieces + second.pieces, 81);
});

test('南航 784：单批不拆行，起飞取离港节点', () => {
  const records = adapter.parse(SINGLE_ROWS, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.batch_label, null);
  assert.equal(record.pieces, null);
  assert.equal(record.flight_no, 'CK621');
  assert.equal(record.origin, 'CHONGQING');
  assert.equal(record.destination, 'TORONTO');
  assert.equal(record.departure_time, '2026-11-15 14:20');
  assert.equal(record.arrival_time, '2026-11-16 04:50');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已交付');
  assert.equal(record.milestones.length, 3);
  assert.deepEqual(record.milestones[0], {
    time: '2026-11-15 14:20', station: 'Chongqing', flight: 'CK621', event: 'Departed', pieces: 45,
  });
});

test('南航 784：分批时落地口径按节点文案判（预计 / 计划）', () => {
  const rows = [
    ['2026-11-15 07:28', 'PUDONG', '', 'Cargo has been received.', '81', '1524'],
    ['2026-11-15 15:54', 'PUDONG', 'CZ487', 'Cargo has been loaded.', '75', '1298'],
    ['2026-11-15 15:54', 'PUDONG', 'CZ487', 'Flight has taken off.', '', ''],
    ['2026-11-16 10:00', 'TORONTO PE', '', 'Estimated arrival at destination.', '75', '1298'],
    ['2026-11-17 15:43', 'PUDONG', 'CZ485', 'Flight has taken off.', '', ''],
    ['2026-11-17 15:53', 'PUDONG', 'CZ485', 'Cargo has been loaded.', '6', '226'],
    ['2026-11-18 09:00', 'TORONTO PE', '', 'Scheduled arrival at destination.', '6', '226'],
  ];
  const records = adapter.parse(rows, NOW);
  assert.equal(records.length, 2);
  assert.equal(records[0].arrival_kind, '预计');
  assert.equal(records[0].arrival_time, '2026-11-16 10:00');
  assert.equal(records[0].pieces, 75);
  assert.equal(records[1].arrival_kind, '计划');
  assert.equal(records[1].arrival_time, '2026-11-18 09:00');
  assert.equal(records[1].pieces, 6);
});

test('南航 784：表头 / 空行 / 无记录行不算里程碑', () => {
  const rows = [
    ['Local Time', 'City', 'FlightNo', 'Goods Status', 'Piece', 'Weight'],
    ['No Records Found', '', '', '', '', ''],
    [],
  ];
  assert.deepEqual(adapter.parse(rows, NOW), []);
  assert.deepEqual(adapter.parse([], NOW), []);
  assert.deepEqual(adapter.parse(null, NOW), []);
});

test('南航 784：同一事件重复出现只保留一条', () => {
  const rows = [
    ['2026-11-15 14:20', 'PUDONG', 'CZ487', 'Flight has taken off.', '', ''],
    ['2026-11-15 14:20', 'PUDONG', 'CZ487', 'Flight has taken off.', '', ''],
    ['2026-11-15 19:56', 'TORONTO PE', 'CZ487', 'Flight has arrived.', '', ''],
  ];
  const records = adapter.parse(rows, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].milestones.length, 2);
  assert.equal(records[0].flight_no, 'CZ487');
  assert.equal(records[0].destination, 'TORONTO PE');
});

test('南航 784：列数不足的旧版表也能认出航班与状态', () => {
  const rows = [
    ['2026-11-15 14:20', 'PUDONG', 'CZ487', 'Departed'],
    ['2026-11-16 04:50', 'TORONTO PE', 'CZ487', 'Flight has arrived'],
  ];
  const records = adapter.parse(rows, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].flight_no, 'CZ487');
  assert.equal(records[0].departure_time, '2026-11-15 14:20');
  assert.equal(records[0].arrival_time, '2026-11-16 04:50');
  assert.equal(records[0].arrival_kind, '实际');
});

test('南航 784：注册信息与 catalog 一致', () => {
  assert.equal(adapter.code, '784');
  assert.equal(adapter.name, '中国南方航空 China Southern Cargo');
  assert.equal(adapter.page, 'https://tang.csair.com/EN/WebFace/Tang.WebFace.Cargo/AgentAwbBrower.aspx');
  assert.equal(adapter.timeout, 300000);
  assert.equal(typeof adapter.run, 'function');
  assert.equal(typeof adapter.parse, 'function');
});