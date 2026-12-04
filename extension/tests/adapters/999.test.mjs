// 999 中国国际货运航空：解析口径单测。
//
// 夹具全部抄自 Go 版 internal/adapters/airchina_test.go（2026-11-20 用页面会话抓的
// 真实响应）：
//   - FIXTURE_QUERY      999-96191351，CAN→PEK→YVR，CA1328/CA991，48 件 983kg；
//   - FIXTURE_SPLIT      999-97147886，整票 41 件分 29 + 12 两批；
//   - FIXTURE_NOT_FOUND  999-99999992（模 7 合法但查不到）；
//   - FIXTURE_LINKED     只有里程碑图（linkedList）与订舱信息的形状。
// 为了让夹具好读，FIXTURE_QUERY 省略了响应里未被解析使用的 linkedList 大段
// （完整报文见 Go 测试文件），baseInfo / cargoDetails 一字未改。
import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-11-20T14:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/999-airchina.js', '999');

const row = (...cells) => ({ cells });

const FIXTURE_QUERY = JSON.parse(`{
  "status": 1,
  "message": "成功",
  "data": {
    "task_qwjh5d7rt5": [],
    "task_8xqp9mb5ke4": [],
    "task_8i3l1cv68nl": [
      {
        "variableType": "input",
        "variableName": "运单数据",
        "children": [],
        "joinResultSet": 1,
        "childShow": false,
        "variableId": "result",
        "variableVal": [
          {
            "baseInfo": {
              "startAddress": "CAN", "destination": "YVR", "number": "48",
              "weight": "983", "weightUnit": "K", "awbNumber": "999-96191351"
            },
            "cargoDetails": [
              {"status":"MAN(Manifested)","site":"CAN","number":"48","weight":"983","flight":"CA1328/14Nov","time":"2026-11-14 16:38","sortTime":"2026-11-14 16:38:00"},
              {"status":"DEP(Departed)","site":"CAN","number":"48","weight":"983","flight":"CA1328/14Nov","time":"2026-11-14 18:56","sortTime":"2026-11-14 18:56:00"},
              {"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-14 19:54","sortTime":"2026-11-14 19:54:00"},
              {"status":"RCF(Received)","site":"PEK","number":"48","weight":"983","flight":"CA1328","time":"2026-11-14 21:29","sortTime":"2026-11-14 21:29:00"},
              {"status":"RCF(Received)","site":"PEK","number":"48","weight":"983","flight":"CA1328","time":"2026-11-14 22:23","sortTime":"2026-11-14 22:23:00"},
              {"status":"RCF(Received)","site":"YVR","number":"48","weight":"983","flight":"CA991","time":"2026-11-15 09:57","sortTime":"2026-11-15 09:57:00"},
              {"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 10:42","sortTime":"2026-11-15 10:42:00"},
              {"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 12:35","sortTime":"2026-11-15 12:35:00"},
              {"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 12:49","sortTime":"2026-11-15 12:49:00"},
              {"status":"MAN(Manifested)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 13:14","sortTime":"2026-11-15 13:14:00"},
              {"status":"DEP(Departed)","site":"PEK","number":"48","weight":"983","flight":"CA991/15Nov","time":"2026-11-15 14:59","sortTime":"2026-11-15 14:59:00"},
              {"status":"RCF(Received)","site":"YVR","number":"48","weight":"983","flight":"CA991","time":"2026-11-15 19:21","sortTime":"2026-11-15 19:21:00"},
              {"status":"NFD(Notified)","site":"YVR","number":"48","weight":"983","time":"2026-11-16 12:15","sortTime":"2026-11-16 12:15:00"},
              {"status":"DLV(Delivered)","site":"YVR","number":"48","weight":"983","time":"2026-11-16 14:03","sortTime":"2026-11-16 14:03:00"}
            ]
          }
        ]
      }
    ]
  }
}`);

// 999-97147886：29 件走 CA1392/CA991、12 件走 CA1322/CA991，两批各自到 YVR。
const FIXTURE_SPLIT = JSON.parse(`{
  "status": 1,
  "message": "成功",
  "data": {
    "task_8i3l1cv68nl": [
      {
        "variableVal": [
          {
            "baseInfo": {"startAddress":"CAN","destination":"YVR","number":"41","weight":"709","weightUnit":"K","awbNumber":"999-97147886"},
            "cargoDetails": [
              {"status":"MAN(Manifested)","site":"CAN","number":"29","weight":"482","flight":"CA1392/14Nov","time":"2026-11-14 15:56","sortTime":"2026-11-14 15:56:00"},
              {"status":"DEP(Departed)","site":"CAN","number":"29","weight":"482","flight":"CA1392/14Nov","time":"2026-11-14 18:13","sortTime":"2026-11-14 18:13:00"},
              {"status":"RCF(Received)","site":"YVR","number":"29","weight":"482","flight":"CA991","time":"2026-11-15 09:57","sortTime":"2026-11-15 09:57:00"},
              {"status":"DEP(Departed)","site":"PEK","number":"29","weight":"482","flight":"CA991/15Nov","time":"2026-11-15 14:59","sortTime":"2026-11-15 14:59:00"},
              {"status":"RCF(Received)","site":"YVR","number":"29","weight":"482","flight":"CA991","time":"2026-11-15 15:16","sortTime":"2026-11-15 15:16:00"},
              {"status":"DLV(Delivered)","site":"YVR","number":"29","weight":"482","time":"2026-11-17 17:27","sortTime":"2026-11-17 17:27:00"},
              {"status":"MAN(Manifested)","site":"CAN","number":"12","weight":"227","flight":"CA1322/15Nov","time":"2026-11-15 11:41","sortTime":"2026-11-15 11:41:00"},
              {"status":"DEP(Departed)","site":"CAN","number":"12","weight":"227","flight":"CA1322/15Nov","time":"2026-11-15 14:08","sortTime":"2026-11-15 14:08:00"},
              {"status":"DEP(Departed)","site":"PEK","number":"12","weight":"227","flight":"CA991/16Nov","time":"2026-11-16 14:11","sortTime":"2026-11-16 14:11:00"},
              {"status":"RCF(Received)","site":"YVR","number":"12","weight":"227","flight":"CA991","time":"2026-11-16 18:25","sortTime":"2026-11-16 18:25:00"},
              {"status":"DLV(Delivered)","site":"YVR","number":"12","weight":"227","time":"2026-11-17 17:27","sortTime":"2026-11-17 17:27:00"}
            ]
          }
        ]
      }
    ]
  }
}`);

// 999-99999992：模 7 合法但不存在。variableVal 里仍有一条，但没有起降站、没有 cargoDetails。
const FIXTURE_NOT_FOUND = JSON.parse(`{"status":1,"message":"成功","data":{"task_8i3l1cv68nl":[{"variableVal":[{
  "baseInfo":{"number":"0","weight":"0","weightUnit":"","awbNumber":"999-99999992"},
  "linkedList":[
    {"name":"RCS","children":[{"label":"RCS","labelName":"Received","isAlone":false,"active":false}]},
    {"name":"DEP","children":[{"label":"DEP","labelName":"Departed","isAlone":false,"active":false}]},
    {"name":"RCF","children":[{"label":"RCF","labelName":"Received","isAlone":false,"active":false}]},
    {"name":"NFD","children":[{"label":"NFD","labelName":"Notified","isAlone":false,"active":false}]},
    {"name":"DLV","children":[{"label":"DLV","labelName":"Delivered","isAlone":false,"active":false}]}
  ]
}]}]}}`);

// 只有里程碑图与订舱信息：航班号只能从 airpotName 或 bookingInfos 取，时间只有日期。
const FIXTURE_LINKED = JSON.parse(`{"status":1,"message":"成功","data":{"task_8i3l1cv68nl":[{"variableVal":[{
  "baseInfo":{"startAddress":"CAN","destination":"YVR","number":"96","weight":"1966","weightUnit":"K","awbNumber":"999-96191351"},
  "bookingInfos":[
    {"startAddress":"CAN","destination":"PEK","number":"96","weight":"1966.0","flight":"CA1328/14Nov","status":""},
    {"startAddress":"PEK","destination":"YVR","number":"96","weight":"1966.0","flight":"CA991/15Nov","status":"Confirmed"}
  ],
  "linkedList":[
    {"name":"RCS","children":[{"label":"RCS","labelName":"Received","airportName":"CAN","time":"2026-11-14","count":"96","active":true}]},
    {"name":"DEP","children":[{"label":"DEP","labelName":"Departed","airportName":"CAN","time":"2026-11-14","count":"96","airpotName":"CA1328/14Nov","flightNumber":"1328","active":true}]},
    {"name":"RCF","children":[{"label":"RCF","labelName":"Received","airportName":"PEK","time":"2026-11-14","count":"96","active":true}]},
    {"name":"DEP","children":[{"label":"DEP","labelName":"Departed","airportName":"PEK","time":"2026-11-15","count":"96","airpotName":"CA991/15Nov","flightNumber":"991","active":true}]},
    {"name":"RCF","children":[{"label":"RCF","labelName":"Received","airportName":"YVR","time":"2026-11-15","count":"96","active":true}]},
    {"name":"DLV","children":[{"label":"DLV","labelName":"Delivered","airportName":"YVR","time":"2026-11-16","count":"96","active":true}]}
  ]
}]}]}}`);

test('国航 999：真实响应 999-96191351', () => {
  const records = parse(FIXTURE_QUERY, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CA1328/CA991');
  assert.equal(record.origin, 'CAN');
  assert.equal(record.destination, 'YVR');
  assert.equal(record.departure_time, '2026-11-14 18:56');
  // 落地取「目的地 YVR 且不早于起飞」的那条 RCF，早于起飞的 09:57 是脏数据。
  assert.equal(record.arrival_time, '2026-11-15 19:21');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已交付');
  assert.equal(record.pieces, 48);
  assert.equal(record.batch_label, null);
  // README §3：里程碑只有 112/784 需要，国航不返回。
  assert.equal(record.milestones, undefined);
});

test('国航 999：按 cargoDetails 件数分批（29 + 12）', () => {
  const records = parse(FIXTURE_SPLIT, NOW);
  assert.equal(records.length, 2);

  const [first, second] = records;
  assert.equal(first.batch_label, '1/2');
  assert.equal(first.pieces, 29);
  assert.equal(first.flight_no, 'CA1392/CA991');
  assert.equal(first.origin, 'CAN');
  assert.equal(first.destination, 'YVR');
  assert.equal(first.departure_time, '2026-11-14 18:13');
  assert.equal(first.arrival_time, '2026-11-15 15:16');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(first.status, '已交付');

  assert.equal(second.batch_label, '2/2');
  assert.equal(second.pieces, 12);
  assert.equal(second.flight_no, 'CA1322/CA991');
  assert.equal(second.departure_time, '2026-11-15 14:08');
  assert.equal(second.arrival_time, '2026-11-16 18:25');
  assert.equal(second.status, '已交付');

  assert.equal(first.pieces + second.pieces, 41);
});

test('国航 999：查无此单的真实响应不产出记录', () => {
  assert.deepEqual(parse(FIXTURE_NOT_FOUND, NOW), []);
});

test('国航 999：只有里程碑图时用 linkedList 兜底', () => {
  const records = parse(FIXTURE_LINKED, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CA1328/CA991');
  assert.equal(record.departure_time, '2026-11-14');
  assert.equal(record.arrival_time, '2026-11-15');
  assert.equal(record.status, '已交付');
  assert.equal(record.pieces, 96);
});

test('国航 999：连航班号都没有时退到订舱信息', () => {
  const records = parse({
    status: 1,
    data: {
      task_8i3l1cv68nl: [{
        variableVal: [{
          baseInfo: { startAddress: 'PEK', destination: 'FRA', number: '12', awbNumber: '999-12345678' },
          bookingInfos: [
            { startAddress: 'PEK', destination: 'FRA', flight: 'CA931/20Nov', status: 'Confirmed' },
          ],
        }],
      }],
    },
  }, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'CA931');
  assert.equal(record.origin, 'PEK');
  assert.equal(record.destination, 'FRA');
  assert.equal(record.departure_time, null);
  assert.equal(record.arrival_time, null);
  assert.equal(record.arrival_kind, null);
  assert.equal(record.pieces, 12);
});

test('国航 999：节点名变化 / data 为数组 / 空 data 都能兜住', () => {
  const renamed = parse({
    data: {
      task_something_else: [{
        variableVal: [{ baseInfo: { startAddress: 'CAN', destination: 'LAX' } }],
      }],
    },
  }, NOW);
  assert.equal(renamed.length, 1);
  assert.equal(renamed[0].origin, 'CAN');
  assert.equal(renamed[0].destination, 'LAX');

  const direct = parse({
    data: [{ variableVal: [{ baseInfo: { startAddress: 'CAN', destination: 'LAX' } }] }],
  }, NOW);
  assert.equal(direct.length, 1);

  assert.deepEqual(parse({ status: 1, data: {} }, NOW), []);
  assert.deepEqual(parse(null, NOW), []);
});

// 页面路径（DOM 行）：Cargo Details 表带列头，按列头认列。
const PAGE_ROWS = [
  row('Status', 'Site', 'Pieces', 'Weight', 'Flight', 'Time'),
  row('MAN(Manifested)', 'CAN', '29', '482', 'CA1392/14Nov', '2026-11-14 15:56'),
  row('DEP(Departed)', 'CAN', '29', '482', 'CA1392/14Nov', '2026-11-14 18:13'),
  row('RCF(Received)', 'YVR', '29', '482', 'CA991', '2026-11-15 09:57'),
  row('DEP(Departed)', 'PEK', '29', '482', 'CA991/15Nov', '2026-11-15 14:59'),
  row('RCF(Received)', 'YVR', '29', '482', 'CA991', '2026-11-15 15:16'),
  row('DLV(Delivered)', 'YVR', '29', '482', '', '2026-11-17 17:27'),
  row('MAN(Manifested)', 'CAN', '12', '227', 'CA1322/15Nov', '2026-11-15 11:41'),
  row('DEP(Departed)', 'CAN', '12', '227', 'CA1322/15Nov', '2026-11-15 14:08'),
  row('DEP(Departed)', 'PEK', '12', '227', 'CA991/16Nov', '2026-11-16 14:11'),
  row('RCF(Received)', 'YVR', '12', '227', 'CA991', '2026-11-16 18:25'),
  row('DLV(Delivered)', 'YVR', '12', '227', '', '2026-11-17 17:27'),
];

test('国航 999：页面行按表头认列后同样拆两批', () => {
  const records = parse({
    rows: PAGE_ROWS,
    text: 'AWB Number 999-97147886 Origin CAN Destination YVR Total Pieces 41 Weight 709',
  }, NOW);
  assert.equal(records.length, 2);
  assert.equal(records[0].pieces, 29);
  assert.equal(records[0].batch_label, '1/2');
  assert.equal(records[0].flight_no, 'CA1392/CA991');
  assert.equal(records[0].origin, 'CAN');
  assert.equal(records[0].destination, 'YVR');
  assert.equal(records[0].departure_time, '2026-11-14 18:13');
  assert.equal(records[0].arrival_time, '2026-11-15 15:16');
  assert.equal(records[0].status, '已交付');
  assert.equal(records[1].pieces, 12);
  assert.equal(records[1].batch_label, '2/2');
  assert.equal(records[1].flight_no, 'CA1322/CA991');
  assert.equal(records[1].departure_time, '2026-11-15 14:08');
  assert.equal(records[1].arrival_time, '2026-11-16 18:25');
});

test('国航 999：中文表头 + 只有中文状态标签的页面', () => {
  const records = parse({
    rows: [
      row('状态', '航站', '航班号', '时间', '件数', '重量'),
      row('起飞', '重庆', 'CK621', '2026-11-15 21:10', '85', '1623'),
      row('到达', '多伦多', 'CK621', '2026-11-16 04:50', '85', '1623'),
    ],
    text: '件数 85 重量 1623',
  }, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.origin, '重庆');
  assert.equal(record.destination, '多伦多');
  assert.equal(record.flight_no, 'CK621');
  assert.equal(record.departure_time, '2026-11-15 21:10');
  assert.equal(record.arrival_time, '2026-11-16 04:50');
  assert.equal(record.status, '已落地');
  assert.equal(record.pieces, 85);
});

test('国航 999：没有可识别的货物明细时返回空数组', () => {
  assert.deepEqual(parse([row('foo', 'bar')], NOW), []);
  assert.deepEqual(parse({ rows: [], text: 'Cargo Details' }, NOW), []);
});

test('国航 999：页面有多张表时只取带件数列的 Cargo Details 段', () => {
  const records = parse({
    rows: [
      // 航程表（没有件数列）：不应该被当成操作记录。
      row('Flight', 'Origin', 'Destination', 'Time'),
      row('CA1328', 'CAN', 'PEK', '2026-11-14 18:56'),
      row('CA991', 'PEK', 'YVR', '2026-11-15 19:21'),
      // Cargo Details（带件数/重量列）才是事件来源。
      row('Status', 'Site', 'Pieces', 'Weight', 'Flight', 'Time'),
      row('DEP(Departed)', 'CAN', '29', '482', 'CA1392/14Nov', '2026-11-14 18:13'),
      row('RCF(Received)', 'YVR', '29', '482', 'CA991', '2026-11-15 15:16'),
      row('DEP(Departed)', 'CAN', '12', '227', 'CA1322/15Nov', '2026-11-15 14:08'),
      row('RCF(Received)', 'YVR', '12', '227', 'CA991', '2026-11-16 18:25'),
    ],
    text: 'Origin CAN Destination YVR Pieces 41 Weight 709',
  }, NOW);
  assert.equal(records.length, 2);
  assert.deepEqual(records.map((record) => record.pieces), [29, 12]);
  assert.equal(records[0].departure_time, '2026-11-14 18:13');
  assert.equal(records[1].arrival_time, '2026-11-16 18:25');
});

test('国航 999：没有 sortTime 的行排到最后（与 Go 版排序口径一致）', () => {
  const records = parse({
    status: 1,
    data: {
      task_8i3l1cv68nl: [{
        variableVal: [{
          baseInfo: { startAddress: 'CAN', destination: 'YVR', number: '48' },
          cargoDetails: [
            { status: 'DEP(Departed)', site: 'CAN', number: '48', flight: 'CA1328/14Nov', time: '2026-11-14 18:56' },
            { status: 'DLV(Delivered)', site: 'YVR', number: '48' },
            { status: 'RCF(Received)', site: 'YVR', number: '48', time: '2026-11-16 14:03' },
          ],
        }],
      }],
    },
  }, NOW);
  assert.equal(records.length, 1);
  // 空 sortTime 的 DLV 被排到最后（状态取它 → 已交付），落地时间仍取 RCF 的时间。
  assert.equal(records[0].departure_time, '2026-11-14 18:56');
  assert.equal(records[0].arrival_time, '2026-11-16 14:03');
  assert.equal(records[0].status, '已交付');
});

test('国航 999：只有一种件数时保持整票一行', () => {
  const records = parse({
    status: 1,
    data: {
      task_8i3l1cv68nl: [{
        variableVal: [{
          baseInfo: { startAddress: 'CAN', destination: 'YVR', number: '48' },
          cargoDetails: [
            { status: 'DEP(Departed)', site: 'CAN', number: '48', weight: '983', flight: 'CA1328/14Nov', time: '2026-11-14 18:56' },
            { status: 'DEP(Departed)', site: 'PEK', number: '48', weight: '983', flight: 'CA991/15Nov', time: '2026-11-15 14:59' },
            { status: 'RCF(Received)', site: 'YVR', number: '48', weight: '983', flight: 'CA991', time: '2026-11-15 19:21' },
          ],
        }],
      }],
    },
  }, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].pieces, 48);
  assert.equal(records[0].batch_label, null);
  assert.equal(records[0].flight_no, 'CA1328/CA991');
  assert.equal(records[0].arrival_time, '2026-11-15 19:21');
});