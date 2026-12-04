// 112 中国东方航空：解析口径单测。
//
// 夹具全部抄自 Go 版 internal/adapters/ceair_csair_test.go（真实运单形态：
// 112-95642116/120 多程、112-95099605 货物到达、整票 143 件只发了 1 件等），
// 保证插件版与后端的分批/落地口径一致。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/112-ceair.js', '112');

const row = (...cells) => ({ cells });

/** 结果页顶部的整票汇总表（件数 / 重量 / 始发地 / 目的地）。 */
const summaryTable = (pieces, weight, origin, destination) => [
  row('件 数', '重 量(KG)', '始发地', '目的地', '特殊品'),
  row(pieces, weight, origin, destination, 'ECC-电子运单'),
];

// 东航结果页：节点名 + 紧凑日期（20261115 14:20），旧版只有 4 列。
const FOUR_COLUMN_ROWS = [
  row('出发', '20261115 14:20', '重庆', 'CK621'),
  row('货物到达', '20261116 04:50', '多伦多', 'CK621'),
  row('货物提取', '20261116 07:50', '多伦多', ''),
  row('表头', '无关行'),
];

test('东航 112：整票解析（出发/货物到达/货物提取）', () => {
  const records = parse(FOUR_COLUMN_ROWS, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CK621');
  assert.equal(record.origin, '重庆');
  assert.equal(record.destination, '多伦多');
  assert.equal(record.departure_time, '2026-11-15 14:20');
  assert.equal(record.arrival_time, '2026-11-16 04:50');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已交付');
  assert.equal(record.pieces, null);
  assert.equal(record.batch_label, null);

  assert.equal(record.milestones.length, 3);
  const first = record.milestones[0];
  assert.equal(first.time, '2026-11-15 14:20');
  assert.equal(first.station, '重庆');
  assert.equal(first.flight, 'CK621');
  assert.equal(first.event, '出发');
  assert.equal(typeof first.desc, 'string');
  assert.match(first.desc, /出发/);
});

test('东航 112：只有到达节点时标「已落地」', () => {
  const records = parse([
    row('出发', '20261115 14:20', '重庆', 'CK621'),
    row('到达', '20261116 04:50', '多伦多', 'CK621'),
  ], NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].status, '已落地');
  assert.equal(records[0].arrival_kind, '实际');
});

test('东航 112：带分隔符的日期也能解析', () => {
  const records = parse([
    row('出发', '2026-11-15 14:20', '重庆', 'CK621'),
    row('货物到达', '2026-11-16 04:50', '多伦多', 'CK621'),
  ], NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].milestones.length, 2);
  assert.equal(records[0].arrival_time, '2026-11-16 04:50');
});

// 整票 143 件，但运输节点只带 1 件/19kg，剩余 142 件尚未产生运输节点。
// 结果应拆成 2 批（1 件已落地 + 142 件待运），而不是显示成整票。
const SPLIT_ROWS = [
  ...summaryTable('143', '2793', '重庆', '多伦多'),
  row('到达', '多伦多', 'CK621', '20261130', '12:36', '货物和文件已由指定航班运达并被接收', '1', '19'),
  row('货物到达', '多伦多', 'CK621', '20261129', '20:47', '货物已由指定航班运达并被接收', '1', '19'),
  row('出发', '重庆', 'CK621', '20261129', '17:29', '货物已由指定航班从重庆运出', '1', '19'),
  row('收货', '重庆', '', '20261129', '00:56', '从发货人或其代理手中收到出港货物和文件', '143', '2793'),
  row('订舱确认', '重庆', 'CK621', '20261129', '12:55', '货物已订妥指定航班的舱位', '143', '2793'),
];

test('东航 112：详细状态表分批 + 补「待运」批', () => {
  const records = parse(SPLIT_ROWS, NOW);
  assert.equal(records.length, 2);

  const [first, second] = records;
  assert.equal(first.batch_label, '1/2');
  assert.equal(first.pieces, 1);
  assert.equal(first.flight_no, 'CK621');
  assert.equal(first.origin, '重庆');
  assert.equal(first.destination, '多伦多');
  assert.equal(first.departure_time, '2026-11-29 17:29');
  assert.equal(first.arrival_time, '2026-11-29 20:47');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(first.status, '已落地');

  // 里程碑带本批件数/重量（东航专用字段）。
  const departed = first.milestones.find((item) => item.event === '出发');
  assert.equal(departed.pieces, 1);
  assert.equal(departed.weight, '19');

  assert.equal(second.batch_label, '2/2');
  assert.equal(second.pieces, 142);
  assert.equal(second.status, '运输中');
  assert.equal(second.arrival_time, null);
  assert.equal(second.flight_no, null);
  assert.equal(second.origin, '重庆');
  assert.equal(second.destination, '多伦多');

  assert.equal(first.pieces + second.pieces, 143);
});

test('东航 112：整票 85 件不拆批', () => {
  const records = parse([
    ...summaryTable('85', '1623', '重庆', '多伦多'),
    row('出发', '重庆', 'CK621', '20261115', '14:20', '货物已由指定航班从重庆运出', '85', '1623'),
    row('货物到达', '多伦多', 'CK621', '20261115', '18:05', '货物已由指定航班运达并被接收', '85', '1623'),
  ], NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].pieces, 85);
  assert.equal(records[0].batch_label, null);
  assert.equal(records[0].status, '已落地');
  assert.equal(records[0].departure_time, '2026-11-15 14:20');
  assert.equal(records[0].arrival_time, '2026-11-15 18:05');
});

test('东航 112：同一时刻不同件数的两批都保留', () => {
  const records = parse([
    ...summaryTable('3', '56', '重庆', '多伦多'),
    row('出发', '重庆', 'CK621', '20261129', '17:29', '第一批', '1', '19'),
    row('出发', '重庆', 'CK621', '20261129', '17:29', '第二批', '2', '37'),
  ], NOW);
  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.pieces), [1, 2]);
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
});

test('东航 112：两班各自到达（75 + 6 件）', () => {
  const records = parse([
    ...summaryTable('81', '1524', '重庆', '多伦多'),
    row('出发', '重庆', 'CK621', '20261115', '14:20', '第一班', '75', '1298'),
    row('货物到达', '多伦多', 'CK621', '20261115', '19:56', '第一班到达', '75', '1298'),
    row('出发', '重庆', 'CK623', '20261117', '15:43', '第二班', '6', '226'),
    row('货物到达', '多伦多', 'CK623', '20261117', '18:38', '第二班到达', '6', '226'),
  ], NOW);
  assert.equal(records.length, 2);
  assert.equal(records[0].pieces, 75);
  assert.equal(records[0].departure_time, '2026-11-15 14:20');
  assert.equal(records[0].arrival_time, '2026-11-15 19:56');
  assert.equal(records[1].pieces, 6);
  assert.equal(records[1].flight_no, 'CK623');
  assert.equal(records[1].departure_time, '2026-11-17 15:43');
  assert.equal(records[1].arrival_time, '2026-11-17 18:38');
  assert.deepEqual(records.map((record) => record.batch_label), ['1/2', '2/2']);
});

// 112-95642116/120：起飞=首程出发（货物离开始发地），不能取收货，也不能取中转后的出发。
test('东航 112：起飞取首程出发、出发地取首程航站', () => {
  const records = parse([
    row('收货', '20261119 00:17', '香港', ''),
    row('理货完毕', '20261119 00:00', '重庆', ''),
    row('出发', '20261119 07:00', '香港', 'CK264'),
    row('出发', '20261120 12:52', '重庆', 'CK621'),
    row('货物到达', '20261121 06:40', '多伦多', 'CK621'),
  ], NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.departure_time, '2026-11-19 07:00');
  assert.equal(record.origin, '香港');
  assert.equal(record.arrival_time, '2026-11-21 06:40');
  assert.equal(record.flight_no, 'CK264/CK621');
});

// 112-95099605：落地取「货物到达」，不能被次日晚于它的「到达/理货完毕」抢走。
test('东航 112：落地优先取货物到达', () => {
  const records = parse([
    row('收货', '20261117 01:47', '香港', ''),
    row('出发', '20261117 08:40', '香港', 'CK264'),
    row('出发', '20261118 17:57', '重庆', 'CK621'),
    row('货物到达', '20261118 21:47', '多伦多', 'CK621'),
    row('到达', '20261119 06:20', '多伦多', 'CK621'),
    row('理货完毕', '20261119 06:20', '多伦多', ''),
    row('货物提取', '20261119 10:11', '多伦多', ''),
  ], NOW);
  const record = records[0];
  assert.equal(record.departure_time, '2026-11-17 08:40');
  assert.equal(record.arrival_time, '2026-11-18 21:47');
  assert.equal(record.destination, '多伦多');
  assert.equal(record.status, '已交付');
});

test('东航 112：纯文本行兜底（没有单元格时）', () => {
  const records = parse([
    { text: '出发 20261115 14:20 重庆 CK621' },
    { text: '货物到达 20261116 04:50 多伦多 CK621' },
  ], NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.departure_time, '2026-11-15 14:20');
  assert.equal(record.arrival_time, '2026-11-16 04:50');
  assert.equal(record.origin, '重庆');
  assert.equal(record.destination, '多伦多');
  assert.equal(record.flight_no, 'CK621');
  assert.equal(record.milestones.length, 2);
  assert.equal(record.milestones[0].station, '重庆');
});

test('东航 112：显式 summary 参与待运分批', () => {
  const records = parse({
    rows: [
      row('出发', '重庆', 'CK621', '20261129', '17:29', '第一批', '1', '19'),
    ],
    summary: { pieces: 3, weight: '56', origin: '重庆', destination: '多伦多' },
  }, NOW);
  assert.equal(records.length, 2);
  assert.equal(records[0].pieces, 1);
  assert.equal(records[1].pieces, 2);
  assert.equal(records[1].status, '运输中');
});

test('东航 112：没有里程碑时返回空数组', () => {
  assert.deepEqual(parse([row('验证码输入错误')], NOW), []);
  assert.deepEqual(parse([], NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});