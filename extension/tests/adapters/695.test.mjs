import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const { parse } = await loadAdapter('../../src/page/airlines/695-evaair.js', '695');

// 固定「现在」，避免「只有钟面值」的用例受运行日期影响。
const NOW = new Date('2026-01-01T00:00:00');

// 长荣真实返回（695-57162420：HKG→TPE→YYZ，两段都已实际起飞/落地）。
// 抄自 internal/adapters/eva_cargojet_westjet_test.go 的 evaRealJSON。
const REAL = {
  AWBNo: '695-57162420',
  From: 'HKG',
  To: 'YYZ',
  TotalPieces: 39,
  CurrentStatus: '39P / 735.0kg arrived on flight BR0658 at 17:18 on 2026/11/14 in YYZ',
  Status: 'ARR',
  FlightInfoList: [
    {
      FlightNo: 'BR6536 ',
      DepartureDate: '2026/11/14',
      DepartureTime: '04:17 (Actual)',
      ArrivalDate: '2026/11/14 00:00',
      ArrivalTime: '06:20 (Actual)',
      Departure: 'HKG',
      Arrival: 'TPE',
      Pieces: 39,
      Weight: 735,
      Vehicle: 'Air',
    },
    {
      FlightNo: 'BR0658 ',
      DepartureDate: '2026/11/14',
      DepartureTime: '10:05 (Actual)',
      ArrivalDate: '2026/11/14 00:00',
      ArrivalTime: '17:18 (Actual)',
      Departure: 'TPE',
      Arrival: 'YYZ',
      Pieces: 39,
      Weight: 735,
      Vehicle: 'Air',
    },
  ],
};

// 长荣真实返回（695-57873362：总 45 件；后两段都到 YVR——26 件 11-18、19 件 11-19，
// 第 1 段 HKG→TPE 是两批共用的中转）。抄自 Go 测试的 evaSplitJSON。
const SPLIT = {
  AWBNo: '695-57873362',
  From: 'HKG',
  To: 'YVR',
  TotalPieces: 45,
  Status: 'ARR',
  CurrentStatus: '19P / 358.0kg arrived on flight BR0010 at 19:10 on 2026/11/19 in YVR',
  FlightInfoList: [
    {
      FlightNo: 'BR0872 ',
      DepartureDate: '2026/11/18',
      DepartureTime: '20:17 (Actual)',
      ArrivalDate: '2026/11/18 00:00',
      ArrivalTime: '22:03 (Actual)',
      Departure: 'HKG',
      Arrival: 'TPE',
      Pieces: 45,
      Weight: 848,
      Vehicle: 'Air',
    },
    {
      FlightNo: 'BR0010 ',
      DepartureDate: '2026/11/18',
      DepartureTime: '23:55 (Actual)',
      ArrivalDate: '2026/11/18 00:00',
      ArrivalTime: '19:16 (Actual)',
      Departure: 'TPE',
      Arrival: 'YVR',
      Pieces: 26,
      Weight: 490,
      Vehicle: 'Air',
    },
    {
      FlightNo: 'BR0010 ',
      DepartureDate: '2026/11/19',
      DepartureTime: '23:59 (Actual)',
      ArrivalDate: '2026/11/19 00:00',
      ArrivalTime: '19:10 (Actual)',
      Departure: 'TPE',
      Arrival: 'YVR',
      Pieces: 19,
      Weight: 358,
      Vehicle: 'Air',
    },
  ],
};

test('695 长荣：单票两段解析（实际到达）', () => {
  const records = parse(REAL, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'BR6536/BR0658');
  assert.equal(record.origin, 'HKG');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.pieces, 39);
  assert.equal(record.departure_time, '2026-11-14 04:17');
  assert.equal(record.arrival_time, '2026-11-14 17:18');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已落地');
  assert.equal(record.batch_label, null);
});

test('695 长荣：两段都到目的站时拆成两批', () => {
  const records = parse(SPLIT, NOW);
  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);

  const first = records[0];
  assert.equal(first.flight_no, 'BR0872/BR0010');
  assert.equal(first.origin, 'HKG');
  assert.equal(first.destination, 'YVR');
  assert.equal(first.pieces, 26);
  assert.equal(first.departure_time, '2026-11-18 20:17');
  assert.equal(first.arrival_time, '2026-11-18 19:16');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(first.status, '已落地');

  const second = records[1];
  assert.equal(second.flight_no, 'BR0872/BR0010');
  assert.equal(second.pieces, 19);
  assert.equal(second.departure_time, '2026-11-18 20:17');
  assert.equal(second.arrival_time, '2026-11-19 19:10');
  assert.equal(second.arrival_kind, '实际');

  // 两批件数合计等于运单总件数（Go 版测试同样校核这一点）。
  assert.equal(first.pieces + second.pieces, 45);
});

test('695 长荣：口径后缀 预计 / 计划 与只有钟面值的时间', () => {
  const planned = {
    AWBNo: '695-00000001',
    From: 'HKG',
    To: 'TPE',
    TotalPieces: 10,
    Status: 'DEP',
    FlightInfoList: [{
      FlightNo: 'BR0868',
      DepartureDate: '2026/11/20',
      DepartureTime: '23:50 (Scheduled)',
      ArrivalDate: '2026/11/21 00:00',
      ArrivalTime: '06:30 (Estimated)',
      Departure: 'HKG',
      Arrival: 'TPE',
      Pieces: 10,
      Vehicle: 'Air',
    }],
  };
  const record = parse(planned, NOW)[0];
  assert.equal(record.departure_time, '2026-11-20 23:50');
  assert.equal(record.arrival_time, '2026-11-21 06:30');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.status, '运输中');

  // 站点只给钟面值（没有日期）时按「今天」补，和 Go 版的 timestr 口径一致。
  const clockOnly = parse({
    AWBNo: '695-00000002',
    From: 'HKG',
    To: 'TPE',
    FlightInfoList: [{
      FlightNo: 'BR0869',
      DepartureDate: '',
      DepartureTime: '08:00 (Actual)',
      ArrivalTime: '12:30 (Actual)',
      Departure: 'HKG',
      Arrival: 'TPE',
      Vehicle: 'Air',
    }],
  }, NOW)[0];
  assert.equal(clockOnly.departure_time, '2026-01-01 08:00');
  assert.equal(clockOnly.arrival_time, '2026-01-01 12:30');
  assert.equal(clockOnly.arrival_kind, '实际');
});

test('695 长荣：状态代码转中文，认不出时用 CurrentStatus', () => {
  const leg = {
    FlightNo: 'BR0001', DepartureDate: '2026/11/14', DepartureTime: '01:00 (Actual)',
    ArrivalDate: '2026/11/14', ArrivalTime: '03:00 (Actual)',
    Departure: 'HKG', Arrival: 'TPE', Vehicle: 'Air',
  };
  const withLeg = (extra) => ({ AWBNo: '695-1', From: 'HKG', To: 'TPE', FlightInfoList: [leg], ...extra });

  assert.equal(parse(withLeg({ Status: 'DLV' }), NOW)[0].status, '已交付');
  assert.equal(parse(withLeg({ Status: 'RCS' }), NOW)[0].status, '已收货');
  assert.equal(parse(withLeg({ Status: 'XYZ', CurrentStatus: 'something' }), NOW)[0].status, 'something');
});

test('695 长荣：航班号归一（数字补 BR、卡车段带斜杠）', () => {
  const leg = (extra) => ({
    DepartureDate: '2026/11/14', DepartureTime: '01:00 (Actual)',
    ArrivalDate: '2026/11/14', ArrivalTime: '03:00 (Actual)',
    Departure: 'HKG', Arrival: 'TPE', ...extra,
  });
  const number = (extra) => parse({
    AWBNo: '695-1', From: 'HKG', To: 'TPE', FlightInfoList: [leg(extra)],
  }, NOW)[0].flight_no;

  assert.equal(number({ FlightNo: 'BR6536 ', Vehicle: 'Air' }), 'BR6536');
  assert.equal(number({ FlightNo: '0658', Vehicle: 'Air' }), 'BR0658');
  assert.equal(number({ FlightNo: 'T5', Vehicle: 'Truck' }), 'BR / T5');
});

test('695 长荣：无数据返回空数组', () => {
  assert.deepEqual(parse({ AWBNo: '695-1', FlightInfoList: [] }, NOW), []);
  assert.deepEqual(parse({ AWBNo: '695-1' }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
});