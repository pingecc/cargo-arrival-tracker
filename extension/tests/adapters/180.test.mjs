import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');

function leg(extra) {
  return {
    fltDetail: { carCode: 'KE', fltNo: '0314' },
    origin: 'HKG',
    destination: 'YYZ',
    depDate: '11NOV261724',
    arrvlDate: '12NOV260919',
    ...extra,
  };
}

test('大韩 180：单批解析', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/180-koreanair.js', '180');
  const shipment = {
    shipmentStatus: 'Cargo Arrived',
    fltDetails: [
      leg({
        origin: 'HKG', destination: 'ICN',
        depDate: '1111261724', actualDepDate: '1111261724',
        arrvlDate: '1111262000', actualArrvlDate: '1111262000',
      }),
      leg({
        origin: 'ICN', destination: 'YYZ',
        fltDetail: { carCode: 'KE', fltNo: '8283' },
        depDate: '1111262200', actualDepDate: '1111262200',
        arrvlDate: '1211260919', actualArrvlDate: '1211260919',
      }),
    ],
  };
  const records = parse(shipment, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.arrival_time, '2026-11-12 09:19');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.departure_time, '2026-11-11 17:24');
  assert.equal(record.origin, 'HKG');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.flight_no, 'KE0314/KE8283');
});

test('大韩 180：按 routeNo 拆批', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/180-koreanair.js', '180');
  const shipment = {
    shipmentStatus: 'Part Shipment',
    fltDetails: [
      leg({ routeNo: '2', actualArrvlDate: '1211261000' }),
      leg({ routeNo: '1', actualArrvlDate: '1311261100' }),
    ],
  };
  const records = parse(shipment, NOW);
  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
  assert.equal(records[0].arrival_time, '2026-11-13 11:00');
});

// 180-60538052 用户反馈：头程 PVG-ICN 分批（KE0316 14 件 + KE0886 4 件），
// 二程 ICN-YYZ 复用同一趟 KE0285（18 件）。件数按各批头程算，不能每批取二程整票 18。
test('大韩 180：头程分批、二程共用同一趟时件数取头程', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/180-koreanair.js', '180');
  const records = parse({
    origin: 'PVG', destination: 'YYZ', pieces: 18,
    fltDetails: [
      leg({
        fltDetail: { carCode: 'KE', fltNo: '0316' },
        origin: 'PVG', destination: 'ICN', pieces: 14,
        depDate: '2512260340', actualDepDate: '2512260305',
        arrvlDate: '2512260620', actualArrvlDate: '2512260610',
      }),
      leg({
        fltDetail: { carCode: 'KE', fltNo: '0886' },
        origin: 'PVG', destination: 'ICN', pieces: 4,
        depDate: '2512261310', actualDepDate: '2512261335',
        arrvlDate: '2512261600', actualArrvlDate: '2512261638',
      }),
      leg({
        fltDetail: { carCode: 'KE', fltNo: '0285' },
        origin: 'ICN', destination: 'YYZ', pieces: 18,
        depDate: '2512262340', arrvlDate: '2612260505',
      }),
    ],
  }, NOW);
  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.pieces), [14, 4]);
  assert.deepEqual(records.map((record) => record.flight_no), ['KE0316/KE0285', 'KE0886/KE0285']);
  assert.equal(records[0].arrival_time, '2026-12-26 05:05');
  assert.equal(records[1].arrival_time, '2026-12-26 05:05');
});

test('大韩 180：紧凑日期容错', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/180-koreanair.js', '180');
  const records = parse({
    fltDetails: [leg({ arrvlDate: '121126', depDate: '111126', actualArrvlDate: '' })],
  }, NOW);
  assert.equal(records[0].arrival_time, '2026-11-12');
  assert.equal(records[0].arrival_kind, '计划');
});

test('大韩 180：没有航班段时返回空数组', async () => {
  const { parse } = await loadAdapter('../../src/page/airlines/180-koreanair.js', '180');
  assert.deepEqual(parse({ shipmentStatus: 'Booked' }, NOW), []);
});
