// AWBHub 兜底适配器：用真实页面结构（235-99368544）验证解析口径。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-12-02T12:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/awbhub.js', 'AWBHUB');

const FLIGHTS = [
  {
    flightNo: 'TK6577',
    origin: 'CAN',
    destination: 'IST',
    departure: '2026-11-13 15:01',
    arrival: '2026-11-13 20:52',
    arrivalKind: '实际',
    status: '已到达',
    pieces: 6,
  },
  {
    flightNo: 'TK0287',
    origin: 'IST',
    destination: 'YYZ',
    departure: '2026-11-14 18:29',
    arrival: '2026-11-14 20:46',
    arrivalKind: '实际',
    status: '已交付',
    pieces: 6,
  },
];

test('AWBHub：整票一个批次，起飞取首段、落地取末段', () => {
  const records = parse({ summary: { pieces: 6, status: '已交付' }, flights: FLIGHTS }, NOW);
  assert.equal(records.length, 1);

  const [record] = records;
  assert.equal(record.flight_no, 'TK6577/TK0287');
  assert.equal(record.origin, 'CAN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-11-13 15:01');
  assert.equal(record.arrival_time, '2026-11-14 20:46');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已交付');
  assert.equal(record.pieces, 6);
});

test('AWBHub：分批票按「批次 k/n」拆记录，兼容 11月20日 这种短日期', () => {
  const flights = [
    {
      flightNo: 'AC008', origin: 'HKG', destination: 'YVR',
      departure: '2026-11-20 11:04', arrival: '', arrivalKind: '',
      status: '运输中', pieces: 74, batchLabel: '',
    },
    {
      flightNo: 'AC122', origin: 'YVR', destination: 'YYZ',
      departure: '2026-11-20 19:43', arrival: '', arrivalKind: '',
      status: '已交付', pieces: 14, batchLabel: '1/2',
    },
    {
      flightNo: 'AC114', origin: 'YVR', destination: 'YYZ',
      departure: '2026-11-20 14:10', arrival: '', arrivalKind: '',
      status: '已交付', pieces: 60, batchLabel: '2/2',
    },
  ];
  const records = parse({ summary: { pieces: 74, status: '已交付' }, flights }, NOW);
  assert.equal(records.length, 2);
  assert.equal(records[0].flight_no, 'AC008/AC122');
  assert.equal(records[1].flight_no, 'AC008/AC114');
  assert.equal(records[0].batch_label, '1/2');
  assert.equal(records[0].pieces, 14);
  assert.equal(records[1].pieces, 60);
  assert.equal(records[0].departure_time, '2026-11-20 11:04');
  assert.equal(records[0].destination, 'YYZ');
});

test('AWBHub：没有航段时返回空', () => {
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse({ summary: {}, flights: [] }, NOW), []);
});

test('AWBHub：末段没有实际到达时保留预计口径', () => {
  const flights = [FLIGHTS[0], { ...FLIGHTS[1], arrival: '2026-11-14 21:00', arrivalKind: '预计', status: '运输中' }];
  const [record] = parse({ summary: { pieces: 6 }, flights }, NOW);
  assert.equal(record.arrival_time, '2026-11-14 21:00');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.status, '运输中');
  assert.equal(record.pieces, 6);
});