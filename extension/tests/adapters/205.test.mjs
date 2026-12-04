// 205 全日空 / 098 印度航空 iCargo 共用适配器单测。
//
// 夹具直接取自 Go 版 internal/adapters/icargo_test.go 的 anaShipmentJSON /
// anaSplitsJSON（全日空真实返回：日期是 DD-MM-YYYY，拆分明细带嵌套 sub_splits）。
// 多批夹具是在此基础上按 Go 版 buildICargoRecords 的口径补出来的（Go 测试只有单批），
// 已在用例里注明。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

// 全日空真实运单摘要（icargo_test.go: anaShipmentJSON）
const SHIPMENT = {
  awb_number: '20533910413',
  pieces: 28,
  origin_airport_code: 'CAN',
  destination_airport_code: 'YVR',
  milestones: [
    { milestone: 'ACCEPTED', status: 'done' },
    { milestone: 'DEPARTED', status: 'done' },
    { milestone: 'ARRIVED', status: 'done' },
    { milestone: 'DELIVERED', status: 'to do' },
  ],
  departure_time: '13-11-2026 15:06:00',
  departure_time_postfix: 'A',
  arrival_time: '14-11-2026 10:47:00',
  arrival_time_postfix: 'A',
};

// 全日空真实分批明细（icargo_test.go: anaSplitsJSON，actual_flight_data 为 null）
const SPLITS = [
  {
    split_number: 1,
    pieces: 28,
    milestone_status: 'In Progress',
    split_details: [
      {
        item_id: '1',
        origin_airport_code: 'CAN',
        milestone_status: 'Departed',
        milestone_time: '13-11-2026 15:06:00',
        milestone_time_postfix: 'A',
        pieces: 28,
        carrier_code: 'NH',
        flight_number: '0924',
        actual_flight_data: null,
        sub_splits: [
          {
            item_id: '2',
            origin_airport_code: 'HND',
            milestone_status: 'Arrived',
            milestone_time: '14-11-2026 10:47:00',
            milestone_time_postfix: 'A',
            pieces: 28,
            carrier_code: 'NH',
            flight_number: '0116',
            actual_flight_data: null,
            sub_splits: [],
          },
        ],
      },
    ],
  },
];

const { parse } = await loadAdapter('../../src/page/airlines/205-icargo.js', '205');

test('205 单批：嵌套 sub_splits 合并成一行，航班号用 / 连接', () => {
  const records = parse({
    data: {
      GetShipmentsByAwbs: [SHIPMENT],
      GetShipmentSplitsByAwb: SPLITS,
    },
  }, NOW);

  // 只有 1 个 split -> 仍是整票一行（batch_label 留空）
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.origin, 'CAN');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.pieces, 28);
  assert.equal(record.flight_no, 'NH0924/NH0116');
  // DD-MM-YYYY 必须按「日在前」解析
  assert.equal(record.departure_time, '2026-11-13 15:06');
  assert.equal(record.arrival_time, '2026-11-14 10:47');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已落地');
  assert.equal(record.batch_label, null);
});

test('205 分批：两个 split 拆两行，落地口径 实际 > 预计', () => {
  // 第二个 split 是按 Go 版口径补的（Go 夹具只有单批）：同一航段给了「预计」和「实际」
  // 两个到达，必须取实际，且不因航段顺序而改变。
  const splits = [
    SPLITS[0],
    {
      split_number: 2,
      pieces: 8,
      milestone_status: 'Arrived',
      split_details: [
        {
          item_id: '3',
          origin_airport_code: 'CAN',
          milestone_status: 'Departed',
          milestone_time: '15-11-2026 09:00:00',
          milestone_time_postfix: 'E',
          pieces: 8,
          carrier_code: 'NH',
          flight_number: '0924',
          actual_flight_data: null,
          sub_splits: [],
        },
        {
          item_id: '4',
          origin_airport_code: 'HND',
          milestone_status: 'Arrived',
          milestone_time: '16-11-2026 11:30:00',
          milestone_time_postfix: 'E',
          pieces: 8,
          carrier_code: 'NH',
          flight_number: '0116',
          actual_flight_data: null,
          sub_splits: [],
        },
        {
          item_id: '5',
          origin_airport_code: 'HND',
          milestone_status: 'Arrived',
          milestone_time: '15-11-2026 23:10:00',
          milestone_time_postfix: 'A',
          pieces: 8,
          carrier_code: 'NH',
          flight_number: '0116',
          actual_flight_data: null,
          sub_splits: [],
        },
      ],
    },
  ];

  const records = parse({
    data: {
      GetShipmentsByAwbs: [SHIPMENT],
      GetShipmentSplitsByAwb: splits,
    },
  }, NOW);

  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
  assert.deepEqual(records.map((record) => record.pieces), [28, 8]);
  assert.deepEqual(records.map((record) => record.flight_no), ['NH0924/NH0116', 'NH0924/NH0116']);

  assert.equal(records[1].departure_time, '2026-11-15 09:00');
  assert.equal(records[1].arrival_time, '2026-11-15 23:10');
  assert.equal(records[1].arrival_kind, '实际');
});

test('205 分批缺时间/件数时回退整票口径', () => {
  const splits = [{
    split_number: 1,
    // 没有 pieces -> 用整票 28
    split_details: [
      {
        origin_airport_code: 'CAN',
        milestone_status: 'Departed',
        milestone_time: '13-11-2026 15:06:00',
        milestone_time_postfix: 'A',
        carrier_code: 'NH',
        flight_number: '0924',
        sub_splits: [],
      },
    ],
  }];

  const records = parse({
    data: {
      GetShipmentsByAwbs: [SHIPMENT],
      GetShipmentSplitsByAwb: splits,
    },
  }, NOW);

  assert.equal(records.length, 1);
  assert.equal(records[0].pieces, 28);
  assert.equal(records[0].departure_time, '2026-11-13 15:06');
  // 本批没有到达段 -> 回退整票 arrival_time / 类型
  assert.equal(records[0].arrival_time, '2026-11-14 10:47');
  assert.equal(records[0].arrival_kind, '实际');
});

test('205 无数据：空列表 / 空响应都返回空数组', () => {
  assert.deepEqual(parse({ data: { GetShipmentsByAwbs: [] } }, NOW), []);
  assert.deepEqual(parse({ data: { GetShipmentsByAwbs: [], GetShipmentSplitsByAwb: [] } }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});

test('098 印度航空共用同一脚本与解析口径', async () => {
  const india = await loadAdapter('../../src/page/airlines/205-icargo.js', '098');
  assert.equal(india.code, '098');
  assert.ok(india.codes.includes('098'));

  // 同一份响应，两个前缀解析结果一致
  const payload = {
    data: {
      GetShipmentsByAwbs: [SHIPMENT],
      GetShipmentSplitsByAwb: SPLITS,
    },
  };
  assert.deepEqual(india.parse(payload, NOW), parse(payload, NOW));
});