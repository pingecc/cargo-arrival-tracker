// 297 中华航空 iCargo 适配器单测。
//
// 夹具直接取自 Go 版 internal/adapters/icargo_test.go 的 icargoShipmentJSON /
// icargoSplitsJSON（华航真实响应结构），保证插件与后端口径一致。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

// 华航真实运单摘要（icargo_test.go: icargoShipmentJSON）
const SHIPMENT = {
  awb_number: '29712345675',
  pieces: 14,
  origin_airport_code: 'TPE',
  destination_airport_code: 'LAX',
  milestones: [
    { milestone: 'ACCEPTED', status: 'done' },
    { milestone: 'DEPARTED', status: 'done' },
    { milestone: 'ARRIVED', status: 'done' },
    { milestone: 'DELIVERED', status: 'to do' },
  ],
  departure_time: '2026-11-11T14:38:00+08:00',
  departure_time_postfix: 'A',
  arrival_time: '2026-11-11T20:22:00-08:00',
  arrival_time_postfix: 'A',
};

// 华航真实分批明细（icargo_test.go: icargoSplitsJSON）
const SPLITS = [
  {
    split_number: 1,
    pieces: 41,
    milestone_status: 'ARR',
    split_details: [
      {
        item_id: 1,
        origin_airport_code: 'TPE',
        milestone_status: 'DEP',
        milestone_time: '2026-11-11T14:38:00+08:00',
        milestone_time_postfix: 'A',
        pieces: 41,
        carrier_code: 'CI',
        flight_number: '0062',
        actual_flight_data: {
          carrier_code: 'CI', flight_number: '0062', milestone_time: '2026-11-11T14:38:00+08:00',
        },
        sub_splits: [],
      },
      {
        item_id: 2,
        origin_airport_code: 'LAX',
        milestone_status: 'ARR',
        milestone_time: '2026-11-11T20:22:00-08:00',
        milestone_time_postfix: 'A',
        pieces: 41,
        carrier_code: 'CI',
        flight_number: '0062',
        actual_flight_data: {
          carrier_code: 'CI', flight_number: '0062', milestone_time: '2026-11-11T20:22:00-08:00',
        },
        sub_splits: [],
      },
    ],
  },
  {
    split_number: 2,
    pieces: 6,
    milestone_status: 'DEP',
    split_details: [
      {
        item_id: 3,
        origin_airport_code: 'TPE',
        milestone_status: 'DEP',
        milestone_time: '2026-11-13T10:28:00+08:00',
        milestone_time_postfix: 'A',
        pieces: 6,
        carrier_code: 'CI',
        flight_number: '0062',
        actual_flight_data: {
          carrier_code: 'CI', flight_number: '0062', milestone_time: '2026-11-13T10:28:00+08:00',
        },
        sub_splits: [],
      },
    ],
  },
];

const { parse } = await loadAdapter('../../src/page/airlines/297-chinaairlines.js', '297');

test('297 单批：整票一行，落地取实际到达', () => {
  const records = parse({ data: { GetShipmentsByAwbs: [SHIPMENT] } }, NOW);
  assert.equal(records.length, 1);

  const record = records[0];
  assert.equal(record.origin, 'TPE');
  assert.equal(record.destination, 'LAX');
  assert.equal(record.pieces, 14);
  assert.equal(record.departure_time, '2026-11-11 14:38');
  assert.equal(record.arrival_time, '2026-11-11 20:22');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已落地');
  // 没有分批依据时 batch_label / flight_no 留空
  assert.equal(record.batch_label, null);
  assert.equal(record.flight_no, null);
});

test('297 分批：按 split_number 拆成两行（1/2、2/2）', () => {
  const records = parse({
    data: {
      GetShipmentsByAwbs: [SHIPMENT],
      GetShipmentSplitsByAwb: SPLITS,
    },
  }, NOW);

  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
  assert.deepEqual(records.map((record) => record.pieces), [41, 6]);
  assert.deepEqual(records.map((record) => record.flight_no), ['CI0062', 'CI0062']);

  const [first, second] = records;
  assert.equal(first.departure_time, '2026-11-11 14:38');
  assert.equal(first.arrival_time, '2026-11-11 20:22');
  assert.equal(first.arrival_kind, '实际');

  // 第二批只有起飞、还没落地 → 起飞用本批，落地回退整票时间（同 Go 版）
  assert.equal(second.departure_time, '2026-11-13 10:28');
  assert.equal(second.arrival_time, '2026-11-11 20:22');
});

test('297 无数据：空列表 / 空响应都返回空数组', () => {
  assert.deepEqual(parse({ data: { GetShipmentsByAwbs: [] } }, NOW), []);
  assert.deepEqual(parse({ data: { GetShipmentsByAwbs: [], GetShipmentSplitsByAwb: [] } }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});

test('297 兼容裸 data 与显式命名的响应形态', () => {
  const bare = parse({ GetShipmentsByAwbs: [SHIPMENT] }, NOW);
  assert.equal(bare.length, 1);
  assert.equal(bare[0].arrival_time, '2026-11-11 20:22');

  const named = parse({ shipments: [SHIPMENT], splits: SPLITS }, NOW);
  assert.equal(named.length, 2);
});

test('297 没有时间就不标落地口径', () => {
  const records = parse({
    data: {
      GetShipmentsByAwbs: [{
        origin_airport_code: 'TPE',
        destination_airport_code: 'LAX',
        arrival_time_postfix: 'S',
        milestones: [],
      }],
    },
  }, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].arrival_time, null);
  assert.equal(records[0].arrival_kind, null);
});

test('297 落地口径 实际 > 预计 > 计划（与航段顺序无关）', () => {
  const shipment = {
    origin_airport_code: 'TPE',
    destination_airport_code: 'LAX',
    arrival_time: '2026-11-20T20:00:00-08:00',
    arrival_time_postfix: 'S',
    milestones: [{ milestone: 'ARRIVED', status: 'In Progress' }],
  };
  const split = {
    split_number: 1,
    pieces: 3,
    split_details: [
      // 计划到达写在最前，也不能被选中
      {
        origin_airport_code: 'TPE',
        milestone_status: 'ARR',
        milestone_time: '2026-11-20T20:00:00-08:00',
        milestone_time_postfix: 'S',
        carrier_code: 'CI',
        flight_number: '0062',
        sub_splits: [],
      },
      {
        origin_airport_code: 'TPE',
        milestone_status: 'ARRIVED',
        milestone_time: '2026-11-19T18:30:00-08:00',
        milestone_time_postfix: 'E',
        carrier_code: 'CI',
        flight_number: '0062',
        sub_splits: [],
      },
      {
        origin_airport_code: 'TPE',
        milestone_status: 'ARR',
        milestone_time: '2026-11-19T17:45:00-08:00',
        milestone_time_postfix: 'A',
        carrier_code: 'CI',
        flight_number: '0062',
        sub_splits: [],
      },
    ],
  };

  const records = parse({ shipments: [shipment], splits: [split] }, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].arrival_time, '2026-11-19 17:45');
  assert.equal(records[0].arrival_kind, '实际');
  assert.equal(records[0].origin, 'TPE');
  assert.equal(records[0].pieces, 3);
});

test('297 嵌套 sub_splits 按深度展平，航班号去重保序', () => {
  const split = {
    split_number: 1,
    pieces: 5,
    split_details: [
      {
        origin_airport_code: 'TPE',
        milestone_status: 'DEP',
        milestone_time: '2026-11-11T14:38:00+08:00',
        milestone_time_postfix: 'A',
        carrier_code: 'CI',
        flight_number: '0062',
        sub_splits: [
          {
            origin_airport_code: 'HND',
            milestone_status: 'DEP',
            milestone_time: '2026-11-11T18:00:00+09:00',
            milestone_time_postfix: 'A',
            carrier_code: 'CI',
            flight_number: '0063',
            sub_splits: [
              {
                origin_airport_code: 'LAX',
                milestone_status: 'ARR',
                milestone_time: '2026-11-11T20:22:00-08:00',
                milestone_time_postfix: 'A',
                carrier_code: 'CI',
                flight_number: '0063',
                sub_splits: [],
              },
            ],
          },
        ],
      },
    ],
  };

  const records = parse({ shipments: [SHIPMENT], splits: [split] }, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].flight_no, 'CI0062/CI0063');
  assert.equal(records[0].arrival_time, '2026-11-11 20:22');
});