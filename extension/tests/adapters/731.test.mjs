import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/731-xiamenair.js', '731');

// 厦门航空 GetCargoBkCY 的真实返回（731-90271941，2026-11-12 抓取）。
// 对应 internal/adapters/regional_test.go 的 xiamenAirRealJSON。
const ARRIVED = {
  total: 1,
  data: [{
    TRABID: '73190271941',
    SAIRPORT1: 'XMN',
    EAIRPORT1: 'YVR',
    dt: '2026-11-12 08:54',
    node: '到达',
    nodeENAME: 'Arrival',
    detail: '提货电话:配载航班:MF805/r/n航班日期:2026-11-11&nbsp58件1087KG<br/>',
    orderNum: 4,
    SAIRPORTEName: 'XMN',
    EAIRPORTEName: 'YVR',
  }],
};

// 在途票：只有「收运」节点，dt 不是落地时间。
const IN_TRANSIT = {
  total: 1,
  data: [{
    TRABID: '73190271941',
    SAIRPORTEName: 'XMN',
    EAIRPORTEName: 'YVR',
    dt: '2026-11-15 20:00',
    node: '收运',
    nodeENAME: 'Acceptance',
    detail: '配载航班:MF801 航班日期:2026-11-16 12件300KG',
  }],
};

// 航班动态（SearchDynamics）的真实返回节选（2026-11-11 MF805）。
const DYNAMICS = {
  Status: { Status: 'Success' },
  ViewList: [
    { Total: 0, ViewList: [] },
    {
      Total: 1,
      ViewList: [{
        FlightDateString: '00:00',
        STDString: '22:40',
        ETDString: '',
        ATDString: '22:52',
        STAString: '09:40',
        ATAString: '08:54',
        Deft: 1,
        Daft: 1,
        Airline: 'MF',
        FlightNo: 'MF805',
        Departure: 'XMN',
        Arrival: 'YVR',
      }],
    },
  ],
};

function clone(payload) {
  return JSON.parse(JSON.stringify(payload));
}

test('厦航 731：真实报文落地时间按温哥华冬令时换算（UTC-8）', () => {
  const records = parse(ARRIVED, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  // 北京时间 11-12 08:54 -> 温哥华 11-11 16:54
  assert.equal(record.arrival_time, '2026-11-11 16:54');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已落地');
  assert.equal(record.flight_no, 'MF805');
  assert.equal(record.origin, 'XMN');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.pieces, 58);
  // 整票一行，不分批
  assert.equal(record.batch_label, null);
  // 没有航班动态时起飞时间留空（留给第二步补）
  assert.equal(record.departure_time, null);
});

test('厦航 731：固定偏移不随夏令时变化', () => {
  const payload = clone(ARRIVED);
  payload.data[0].dt = '2026-07-12 08:54';
  // 夏天温哥华是 UTC-7，但业务约定按 UTC-8 固定换算
  assert.equal(parse(payload, NOW)[0].arrival_time, '2026-07-11 16:54');
});

test('厦航 731：IANA 时区名可以换算（具体偏移随 tzdata）', () => {
  // 这里不断言 16:54：温哥华在浏览器 tzdata 里可能是 PST(UTC-8)，也可能已经是
  // 全年 PDT(UTC-7)（BC 省有永久夏令时的立法，不同 tzdata 版本结果不同）。
  // Go 版对 IANA 时区也只校验「能换算」，口径由 UTC-8 固定偏移保证。
  const records = parse(ARRIVED, { now: NOW, arrivalTZ: 'America/Vancouver' });
  assert.match(records[0].arrival_time, /^2026-11-11 1[67]:54$/);
});

test('厦航 731：时区认不出时保留站点原文', () => {
  const records = parse(ARRIVED, { now: NOW, arrivalTZ: 'Not/AZone' });
  assert.equal(records[0].arrival_time, '2026-11-12 08:54');
});

test('厦航 731：收运节点不能当落地时间', () => {
  const records = parse(IN_TRANSIT, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.arrival_time, null);
  assert.equal(record.arrival_kind, null);
  assert.equal(record.status, '收运');
  assert.equal(record.flight_no, 'MF801');
  assert.equal(record.pieces, 12);
});

test('厦航 731：航班动态补实际起飞时间', () => {
  const records = parse(ARRIVED, { now: NOW, dynamics: DYNAMICS });
  assert.equal(records[0].departure_time, '2026-11-11 22:52');
  // 到达侧已有「到达」节点，落地时间不受动态影响
  assert.equal(records[0].arrival_time, '2026-11-11 16:54');
});

test('厦航 731：未落地时用航班动态的 ATA 补落地并跨天换算', () => {
  const dynamics = {
    ViewList: [{
      FlightNo: 'MF801',
      STDString: '22:40',
      ATDString: '22:52',
      STAString: '09:40',
      ATAString: '08:54',
    }],
  };
  const records = parse(IN_TRANSIT, { now: NOW, dynamics });
  assert.equal(records[0].departure_time, '2026-11-16 22:52');
  // 到达 08:54 早于起飞 22:52 -> 次日 11-17 08:54（北京）-> 温哥华 11-16 16:54
  assert.equal(records[0].arrival_time, '2026-11-16 16:54');
  assert.equal(records[0].arrival_kind, '实际');
});

test('厦航 731：动态只有 STA 时按计划口径补落地', () => {
  const dynamics = {
    ViewList: [{ FlightNo: 'MF801', STDString: '22:40', ETDString: '23:05', STAString: '09:40' }],
  };
  const records = parse(IN_TRANSIT, { now: NOW, dynamics });
  // 起飞 23:05 -> 到达 09:40 次日；北京 11-17 09:40 -> 温哥华 11-16 17:40
  assert.equal(records[0].arrival_time, '2026-11-16 17:40');
  assert.equal(records[0].arrival_kind, '计划');
});

test('厦航 731：动态里没有目标航班时不影响结果', () => {
  const records = parse(IN_TRANSIT, { now: NOW, dynamics: DYNAMICS });
  assert.equal(records[0].departure_time, null);
  assert.equal(records[0].arrival_time, null);
});

test('厦航 731：total=0 / 空 data / 空返回都不产出记录', () => {
  assert.deepEqual(parse({ total: 0, data: [] }, NOW), []);
  assert.deepEqual(parse({ total: 1, data: [] }, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
});