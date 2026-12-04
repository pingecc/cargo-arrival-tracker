import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const { parse } = await loadAdapter('../../src/page/airlines/489-cargojet.js', '489');

const NOW = new Date('2026-01-01T00:00:00');

// APEX 结果表（按表头文字定位列），行列数据抄自 Go 测试里的 cargojetResultHTML。
const SINGLE = {
  header: ['AWB No.', 'Flight No.', 'Origin', 'Destination', 'Arrival Date / Time', 'Status'],
  rows: [['489-12345675', 'CJ 612', 'YHM', 'YYZ', '2026-11-15 18:40', 'ARRIVED']],
};

// 多段中转：起飞取第一段、落地取最后一段。
const MULTI = {
  header: ['Flight', 'From', 'To', 'Departure', 'Arrival'],
  rows: [
    ['CJ 100', 'YVR', 'YHM', '2026-11-15 08:00', '2026-11-15 12:30'],
    ['CJ 200', 'YHM', 'YYZ', '2026-11-15 14:00', '2026-11-15 18:40'],
  ],
};

test('489 Cargojet：单行结果解析', () => {
  const records = parse({ text: '', tables: [SINGLE] }, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CJ 612');
  assert.equal(record.origin, 'YHM');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.arrival_time, '2026-11-15 18:40');
  assert.equal(record.status, '已落地');
  assert.equal(record.pieces, null);
  // Cargojet 没有分批判据：整票一行（与 Go 版一致）。
  assert.equal(record.batch_label, null);
});

test('489 Cargojet：多段取首段起飞 + 末段落地', () => {
  const records = parse({ tables: [MULTI] }, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CJ 100/CJ 200');
  assert.equal(record.origin, 'YVR');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-11-15 08:00');
  assert.equal(record.arrival_time, '2026-11-15 18:40');
  assert.equal(record.status, null);
  assert.equal(record.batch_label, null);
});

test('489 Cargojet：落地口径 实际 > 预计 > 计划', () => {
  const mixed = {
    header: ['Flight', 'Actual Arrival', 'Estimated Arrival', 'Scheduled Arrival'],
    rows: [['CJ 9', '', '2026-11-16 10:00', '2026-11-16 09:00']],
  };
  const estimated = parse({ tables: [mixed] }, NOW)[0];
  assert.equal(estimated.arrival_time, '2026-11-16 10:00');
  assert.equal(estimated.arrival_kind, '预计');

  const scheduled = parse({
    tables: [{
      header: ['Flight', 'Scheduled Arrival'],
      rows: [['CJ 9', '2026-11-16 09:00']],
    }],
  }, NOW)[0];
  assert.equal(scheduled.arrival_time, '2026-11-16 09:00');
  assert.equal(scheduled.arrival_kind, '计划');

  const actual = parse({
    tables: [{
      header: ['Flight', 'Actual Arrival', 'Estimated Arrival'],
      rows: [['CJ 9', '2026-11-16 11:20', '2026-11-16 10:00']],
    }],
  }, NOW)[0];
  assert.equal(actual.arrival_time, '2026-11-16 11:20');
  assert.equal(actual.arrival_kind, '实际');
});

test('489 Cargojet：中文 / 非常规表头也能识别', () => {
  const chinese = {
    header: ['航班号', '起飞站', '到达站', '预计到达', '状态'],
    rows: [['CJ 88', 'YVR', 'YYZ', '2026-11-17 21:05', 'DELAYED']],
  };
  const record = parse({ tables: [chinese] }, NOW)[0];
  assert.equal(record.flight_no, 'CJ 88');
  assert.equal(record.arrival_time, '2026-11-17 21:05');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.status, '延误');
});

test('489 Cargojet：时间写法归一（15-11-2026 18:40）', () => {
  const odd = {
    header: ['Flight No.', 'Origin', 'Destination', 'Arrival Date / Time'],
    rows: [['CJ 612', 'YHM', 'YYZ', '15-11-2026 18:40']],
  };
  assert.equal(parse({ tables: [odd] }, NOW)[0].arrival_time, '2026-11-15 18:40');
});

test('489 Cargojet：多张表时挑有轨迹的那张', () => {
  const noise = { header: ['Menu', 'Value'], rows: [['A', '1'], ['B', '2'], ['C', '3']] };
  const records = parse({ tables: [noise, SINGLE] }, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].flight_no, 'CJ 612');
});

test('489 Cargojet：运单号无效时抛 not-found', () => {
  assert.throws(
    () => parse({
      text: 'The AWB number you have entered is not valid, please enter a valid AWB number.',
      tables: [],
    }, NOW),
    (error) => {
      assert.equal(error.name, 'ATError');
      assert.equal(error.code, 'not-found');
      assert.match(error.message, /无效/);
      return true;
    },
  );
});

test('489 Cargojet：无数据返回空数组', () => {
  assert.deepEqual(parse({ text: 'nothing here', tables: [] }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
  // 只有无关表格也不算结果。
  assert.deepEqual(parse({
    text: '',
    tables: [{ header: ['Foo', 'Bar'], rows: [['1', '2']] }],
  }, NOW), []);
});