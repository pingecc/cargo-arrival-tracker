// 014 加拿大航空货运适配器单测。
//
// 主夹具是 Go 版用真实网关 200 报文存下来的
// internal/adapters/testdata/aircanada_gateway_01424865153.json
// （014-24865153：74 件在 YVR 拆批，60 件 AC114、14 件 AC122，均到 YYZ）。
import test from 'node:test';
import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');
const FIXTURE_URL = new URL('../../../internal/adapters/testdata/aircanada_gateway_01424865153.json', import.meta.url);
const FIXTURE = JSON.parse(readFileSync(FIXTURE_URL, 'utf8'));

const { parse } = await loadAdapter('../../src/page/airlines/014-aircanada.js', '014');

test('加航 014：真实网关报文按目的站拆成两批', () => {
  const records = parse(FIXTURE, NOW);
  assert.equal(records.length, 2);

  const [first, second] = records;
  assert.equal(first.batch_label, '1/2');
  assert.equal(second.batch_label, '2/2');

  assert.equal(first.flight_no, 'AC008/AC114');
  assert.equal(second.flight_no, 'AC008/AC122');
  assert.equal(first.origin, 'HKG');
  assert.equal(first.destination, 'YYZ');
  assert.equal(second.destination, 'YYZ');

  // 件数取目的站到达事件上的分批件数（同一航班的 AWA 整票 74 件不应覆盖 FAR）
  assert.equal(first.pieces, 60);
  assert.equal(second.pieces, 14);

  // 起飞取首段 AC008 在起运站的 DEP；落地取各批到达目的站的实际时间
  assert.equal(first.departure_time, '2026-11-20 11:04');
  assert.equal(second.departure_time, '2026-11-20 11:04');
  assert.equal(first.arrival_time, '2026-11-20 20:03');
  assert.equal(second.arrival_time, '2026-11-21 01:28');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(second.arrival_kind, '实际');

  // 状态沿用 Go 网关口径：最新事件摘要；milestones 按 README 只给 112/784
  assert.equal(first.status, 'FBW @YYZ 2026-11-22 15:53');
  assert.equal(first.milestones, undefined);
});

test('加航 014：空报文 / 无航段返回空数组', () => {
  assert.deepEqual(parse({}, NOW), []);
  assert.deepEqual(parse({ trackingResponse: {} }, NOW), []);
  assert.deepEqual(parse({
    trackingResponse: {
      shipmentDetails: { routing: { destination: { station: 'YYZ' } } },
      statusHistory: [],
    },
  }, NOW), []);
});

test('加航 014：只有订舱计划时取计划时间并标「计划」', () => {
  const payload = {
    trackingResponse: {
      bookingInfo: {
        segments: [{
          origin: { station: 'YVR' },
          destination: { station: 'YYZ' },
          flightInfo: {
            date: '2026-11-25',
            flight: 'AC128',
            departure: { time: '00:25' },
            arrival: { time: '06:50' },
          },
        }],
      },
      shipmentDetails: {
        routing: { origin: { station: 'YVR' }, destination: { station: 'YYZ' } },
      },
      statusHistory: [],
    },
  };

  const [record] = parse(payload, NOW);
  assert.equal(record.flight_no, 'AC128');
  assert.equal(record.origin, 'YVR');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-11-25 00:25');
  assert.equal(record.arrival_time, '2026-11-25 06:50');
  assert.equal(record.arrival_kind, '计划');
  assert.equal(record.status, '已订舱（待起飞）');
  assert.equal(record.pieces, null);
});

// 2026-12-25 用户反馈 014-24865842：整票 20 件，12 件已到（FAR 实际），
// 剩余 8 件改配 AC7310，订舱计划 12-28 04:10 到。应补一条在途批次，
// 到达跨天（12-27 21:30 起飞）自动归到 12-28。
test('加航 014：部分到达补一条剩余件数的在途批次', () => {
  const payload = {
    trackingResponse: {
      shipmentDetails: {
        routing: { origin: { station: 'HKG' }, destination: { station: 'YYZ' } },
        awbInfo: { packageDetails: { pieces: 20 } },
      },
      statusHistory: [
        { statusDetail: { current: 'DEP', date: '2026-12-22', time: '11:27', stationCode: 'HKG', flight: 'AC008/22DEC26', pieces: 20 } },
        { statusDetail: { current: 'FAR', date: '2026-12-23', time: '01:55', stationCode: 'YYZ', flight: 'AC7304/23DEC26', pieces: 12 } },
      ],
      bookingInfo: {
        segments: [
          { destination: { station: 'YVR' }, flightInfo: { flight: 'AC008/22DEC26', date: '2026-12-22', departure: { time: '11:27' }, arrival: { time: '07:34' } } },
          { destination: { station: 'YYZ' }, flightInfo: { flight: 'AC7310/27DEC26', date: '2026-12-27', departure: { time: '21:30' }, arrival: { time: '04:10' } } },
        ],
      },
    },
  };
  const records = parse(payload, NOW);
  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.pieces), [12, 8]);
  assert.equal(records[0].arrival_time, '2026-12-23 01:55');
  assert.equal(records[0].arrival_kind, '实际');
  assert.equal(records[1].flight_no, 'AC008/AC7310');
  assert.equal(records[1].arrival_time, '2026-12-28 04:10');
  assert.equal(records[1].arrival_kind, '计划');
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
});

test('加航 014：flightinfo 只有计划班期（schedule）也能落地', () => {
  const payload = {
    trackingResponse: {
      shipmentDetails: {
        routing: { origin: { station: 'HKG' }, destination: { station: 'YYZ' } },
      },
      flightinfo: {
        segments: [{
          flight: 'AC128',
          legs: [{
            origin: { station: 'HKG', schedule: { date: '2026-11-20', time: '10:45' } },
            destination: { station: 'YYZ', schedule: { date: '2026-11-21', time: '06:52' } },
          }],
        }],
      },
      statusHistory: [],
    },
  };

  const [record] = parse(payload, NOW);
  assert.equal(record.flight_no, 'AC128');
  assert.equal(record.departure_time, '2026-11-20 10:45');
  assert.equal(record.arrival_time, '2026-11-21 06:52');
  assert.equal(record.arrival_kind, '计划');
});

test('加航 014：实际 > 预计 > 计划', () => {
  const leg = (destination, origin) => ({
    trackingResponse: {
      shipmentDetails: {
        routing: { origin: { station: 'HKG' }, destination: { station: 'YYZ' } },
      },
      flightinfo: { segments: [{ flight: 'AC128', legs: [{ origin, destination }] }] },
      statusHistory: [],
    },
  });

  const [actual] = parse(leg(
    { station: 'YYZ', inTime: { date: '2026-11-21', time: '06:58' }, onTime: { date: '2026-11-21', time: '06:50' }, schedule: { date: '2026-11-21', time: '06:52' } },
    { station: 'HKG', offTime: { date: '2026-11-21', time: '00:54' }, outTime: { date: '2026-11-21', time: '00:25' }, schedule: { date: '2026-11-21', time: '00:25' } },
  ), NOW);
  assert.equal(actual.arrival_time, '2026-11-21 06:58');
  assert.equal(actual.arrival_kind, '实际');
  assert.equal(actual.departure_time, '2026-11-21 00:54');
  assert.equal(actual.status, '运输中（预计到达 YYZ）');

  const [estimated] = parse(leg(
    { station: 'YYZ', onTime: { date: '2026-11-21', time: '06:50' }, schedule: { date: '2026-11-21', time: '06:52' } },
    { station: 'HKG', outTime: { date: '2026-11-21', time: '00:25' }, schedule: { date: '2026-11-21', time: '00:25' } },
  ), NOW);
  assert.equal(estimated.arrival_time, '2026-11-21 06:50');
  assert.equal(estimated.arrival_kind, '预计');
});

test('加航 014：页面提取的多段合并为一条（起飞首段、落地末段）', () => {
  const records = parse([
    {
      flight_no: 'AC008', origin: 'HKG', destination: 'YVR',
      departure_time: '2026-11-20 11:04', arrival_time: '2026-11-20 06:37',
    },
    {
      flight_no: 'AC128', origin: 'YVR', destination: 'YYZ',
      departure_time: '2026-11-21 00:54', arrival_time: '2026-11-21 06:58',
    },
  ], NOW);

  assert.equal(records.length, 1);
  assert.equal(records[0].flight_no, 'AC008/AC128');
  assert.equal(records[0].origin, 'HKG');
  assert.equal(records[0].destination, 'YYZ');
  assert.equal(records[0].departure_time, '2026-11-20 11:04');
  assert.equal(records[0].arrival_time, '2026-11-21 06:58');
  assert.equal(records[0].batch_label, null);
});

test('加航 014：页面提取的多行目的站相同视为分批', () => {
  const records = parse([
    { flight_no: 'AC114', destination: 'YYZ', arrival_time: '2026-11-20 20:03', pieces: 60 },
    { flight_no: 'AC122', destination: 'YYZ', arrival_time: '2026-11-21 01:28', pieces: 14 },
  ], NOW);

  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
  assert.deepEqual(records.map((record) => record.pieces), [60, 14]);
  assert.equal(records[0].destination, 'YYZ');
});

test('加航 014：页面文本行也能解析', () => {
  const [record] = parse('AC114 HKG YYZ 2026-11-20 20:03 60 PCS', NOW);
  assert.equal(record.flight_no, 'AC114');
  assert.equal(record.origin, 'HKG');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.arrival_time, '2026-11-20 20:03');
  assert.equal(record.pieces, 60);
});
