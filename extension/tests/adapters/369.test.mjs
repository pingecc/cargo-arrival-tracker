import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/369-yunfreight.js', '369');

// YunExpress 接口实测结构，对应 internal/adapters/regional_test.go 的
// yunFreightArrivedJSON / yunFreightInTransitJSON。
const ARRIVED = {
  AirwayBillNumber: '36912345675',
  Status: '1',
  LatestEvent: {
    TrackCode: 'ARR',
    ProcessTime: '2026-11-14 09:20:00',
    ProcessContent: 'Arrived at destination',
  },
  FlightDetail: {
    OriginAirport: 'CAN',
    StopoverAirport: 'HND',
    DestAirport: 'YVR',
    FlightNo: 'NH0924',
    ExpectDepartTime: '2026-11-13 15:06',
    ExpectArrivalTime: '2026-11-14 10:47',
    Piece: 28,
    Carrier: 'NH',
  },
  TrackDetails: [
    {
      TrackCode: 'DEP', ProcessTime: '2026-11-13 15:06:00', ProcessContent: 'Departed from origin', Piece: 28, FlightNo: 'NH0924',
    },
    {
      TrackCode: 'ARR', ProcessTime: '2026-11-14 09:20:00', ProcessContent: 'Arrived at destination', Piece: 28, FlightNo: 'NH0116',
    },
  ],
};

const IN_TRANSIT = {
  AirwayBillNumber: '36912345675',
  Status: '1',
  LatestEvent: { TrackCode: 'DEP', ProcessContent: 'Departed' },
  FlightDetail: {
    OriginAirport: 'HKG',
    DestAirport: 'LAX',
    FlightNo: 'CX880',
    ExpectDepartTime: '2026-11-15 08:00',
    ExpectArrivalTime: '2026-11-15 20:30',
    Piece: 5,
  },
  TrackDetails: [
    { TrackCode: 'DEP', ProcessTime: '2026-11-15 08:05:00', ProcessContent: 'Departed from origin' },
  ],
};

function clone(value) {
  return JSON.parse(JSON.stringify(value));
}

test('云途 369：实际到达优先于预计落地', () => {
  const records = parse([ARRIVED], NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.arrival_time, '2026-11-14 09:20');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.departure_time, '2026-11-13 15:06');
  assert.equal(record.origin, 'CAN');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.flight_no, 'NH0924');
  assert.equal(record.status, 'ARR');
  assert.equal(record.pieces, 28);
  assert.equal(record.batch_label, null);
});

test('云途 369：在途票用预计落地', () => {
  const records = parse([IN_TRANSIT], NOW);
  const record = records[0];
  assert.equal(record.arrival_time, '2026-11-15 20:30');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.status, 'DEP');
  assert.equal(record.flight_no, 'CX880');
  assert.equal(record.pieces, 5);
});

test('云途 369：Status=0 表示查不到', () => {
  const payload = {
    AirwayBillNumber: '36900000000',
    Status: '0',
    TrackDetails: null,
    LatestEvent: null,
    FlightDetail: null,
  };
  assert.deepEqual(parse([payload], NOW), []);
});

test('云途 369：没有 FlightDetail 时退回轨迹里的航班/件数', () => {
  const payload = {
    AirwayBillNumber: '36912345675',
    Status: '1',
    LatestEvent: { TrackCode: 'ARR' },
    FlightDetail: null,
    TrackDetails: [{
      TrackCode: 'ARR',
      ProcessTime: '2026-11-16 07:15:00',
      ProcessContent: 'Arrived',
      Piece: 3,
      FlightNo: 'NH0116',
    }],
  };
  const record = parse([payload], NOW)[0];
  assert.equal(record.arrival_time, '2026-11-16 07:15');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.flight_no, 'NH0116');
  assert.equal(record.pieces, 3);
});

test('云途 369：多条到达事件取最晚的一条', () => {
  const payload = clone(ARRIVED);
  payload.TrackDetails = [
    { TrackCode: 'ARR', ProcessTime: '2026-11-14 09:20:00', ProcessContent: 'Arrived at destination' },
    { TrackCode: 'DEP', ProcessTime: '2026-11-13 15:06:00', ProcessContent: 'Departed from origin' },
    { TrackCode: 'DLV', ProcessTime: '2026-11-15 11:40:00', ProcessContent: 'Delivered to consignee' },
  ];
  const record = parse([payload], NOW)[0];
  assert.equal(record.arrival_time, '2026-11-15 11:40');
  assert.equal(record.arrival_kind, '实际');
});

test('云途 369：数组里按运单号挑，挑不到用第一条', () => {
  const other = clone(IN_TRANSIT);
  other.AirwayBillNumber = '36999999999';
  const picked = parse([other, ARRIVED], { now: NOW, number: '369-12345675' });
  assert.equal(picked[0].flight_no, 'NH0924');

  const fallback = parse([other], { now: NOW, number: '369-12345675' });
  assert.equal(fallback[0].flight_no, 'CX880');
});

test('云途 369：单条对象也能解析；空数组返回空', () => {
  assert.equal(parse(ARRIVED, NOW)[0].flight_no, 'NH0924');
  assert.deepEqual(parse([], NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});