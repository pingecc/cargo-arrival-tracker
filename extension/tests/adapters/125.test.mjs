import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

test('IAG 125：解析实际落地与航班', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/125-iag.js', '125');
  const payload = {
    awb: { originCode: 'hkg', destinationCode: 'yyz', totalPackages: 41 },
    journeyStations: [
      {
        flightNumber: 'CX357',
        location: { code: 'HKG' },
        milestones: [
          { milestoneCode: 'DEP', entries: [{ eventTime: '11NOV2026 17:24', status: 'A' }] },
        ],
      },
      {
        flightNumber: 'CX888',
        location: { code: 'YVR' },
        milestones: [
          { milestoneCode: 'ARR', entries: [{ eventTime: '11NOV2026 21:25', status: 'A' }] },
        ],
      },
    ],
  };
  const records = parse(payload, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CX357/CX888');
  assert.equal(record.origin, 'HKG');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.pieces, 41);
  assert.equal(record.departure_time, '2026-11-11 17:24');
  assert.equal(record.arrival_time, '2026-11-11 21:25');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已落地');
});

test('IAG 125：只有计划条目时标「计划」', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/125-iag.js', '125');
  const payload = {
    awb: { originCode: 'HKG', destinationCode: 'YYZ', totalPackages: 2 },
    journeyStations: [
      { flightNumber: 'BA001', milestones: [
        { milestoneCode: 'ARR', entries: [{ arrivalTime: '13NOV2026 10:30', status: 'S' }] },
      ] },
    ],
  };
  const [record] = parse(payload, NOW);
  assert.equal(record.arrival_time, '2026-11-13 10:30');
  assert.equal(record.arrival_kind, '计划');
});

test('IAG 125：已交付但无 ARR 时用 DLV 兜底', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/125-iag.js', '125');
  const payload = {
    awb: { originCode: 'HKG', destinationCode: 'YYZ' },
    journeyStations: [
      { flightNumber: 'CX001', milestones: [
        { milestoneCode: 'DLV', entries: [{ eventTime: '14NOV2026 08:00', status: 'A' }] },
      ] },
    ],
  };
  const [record] = parse(payload, NOW);
  assert.equal(record.arrival_time, '2026-11-14 08:00');
  assert.equal(record.status, '已交付');
});

test('IAG 125：空报文返回空数组', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/125-iag.js', '125');
  assert.deepEqual(parse({}, NOW), []);
});