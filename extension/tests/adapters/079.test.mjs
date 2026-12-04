import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

const NOW = new Date('2026-01-01T00:00:00');
const { parse } = await loadAdapter('../../src/page/airlines/079-pal.js', '079');

// 菲律宾航空 GetAWBTrackingRecord 的真实返回（079-36582501，2026-11-20 抓取）。
// 对应 internal/adapters/pal_test.go 的 palRealPayload。
const PAYLOAD = {
  Table0: [
    {
      AWBStatus: 'BKD', FlightNo: 'PR-403', FlightDate: '28 Oct 2026', Origin: 'SEL', Destination: 'YTO', Pieces: '81', GrossWeight: '651.000',
    },
    {
      AWBStatus: 'EXE', FlightNo: 'PR-118', FlightDate: '31 Oct 2026', Origin: 'SEL', Destination: 'YTO', Pieces: '81', GrossWeight: '651.000',
    },
    {
      AWBStatus: 'DEP', FlightNo: 'PR-403', FlightDate: '28 Oct 2026', Origin: 'SEL', Destination: 'YTO', Pieces: '81', GrossWeight: '651.000',
    },
    {
      AWBStatus: 'RCF', FlightNo: 'PR-403', FlightDate: '28 Oct 2026', Origin: 'SEL', Destination: 'MNL', Pieces: '81', GrossWeight: '651.000',
    },
    {
      AWBStatus: 'DLV', FlightNo: 'PR-118', FlightDate: '15 Nov 2026', Origin: 'SEL', Destination: 'YTO', Pieces: '81', GrossWeight: '651.000',
    },
  ],
  Table1: [{ AWBNo: '36582501', ReferenceNumber: '20261020054059470' }],
  Table2: [{ AWBNo: '36582501', AWBStatus: '11' }],
  Table3: [
    {
      Action: 'BKD', Station: 'ICN', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26 20:30', ActualArrivalTime: '28 Oct 26 23:50', ActualPieces: '81',
    },
    {
      Action: 'BKD', Station: 'MNL', FlightNo: 'PR-118', ETD: '19:30 31 Oct 26', ETA: '23:10 31 Oct 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '31 Oct 26 04:10', ActualArrivalTime: '30 Oct 26 19:00', ActualPieces: '81',
    },
    {
      Action: 'EXE', Station: 'ICN', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26', ActualArrivalTime: '28 Oct 26', ActualPieces: '81',
    },
    {
      Action: 'RCS', Station: 'ICN', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26 20:30', ActualArrivalTime: '28 Oct 26 23:50', ActualPieces: '81',
    },
    {
      Action: 'MAN', Station: 'ICN', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26 20:30', ActualArrivalTime: '28 Oct 26 23:50', ActualPieces: '81',
    },
    {
      Action: 'ARR', Station: 'MNL', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26 20:30', ActualArrivalTime: '28 Oct 26 23:30', ActualPieces: '81',
    },
    {
      Action: 'RCF', Station: 'MNL', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26 20:30', ActualArrivalTime: '28 Oct 26 23:30', ActualPieces: '81',
    },
    {
      Action: 'PRE', Station: 'MNL', FlightNo: 'PR-118', ETD: '20:10 15 Nov 26', ETA: '23:00 15 Nov 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '15 Nov 26 20:10', ActualArrivalTime: '15 Nov 26 23:00', ActualPieces: '81',
    },
    {
      Action: 'MAN', Station: 'MNL', FlightNo: 'PR-118', ETD: '20:10 15 Nov 26', ETA: '23:00 15 Nov 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '15 Nov 26 20:10', ActualArrivalTime: '15 Nov 26 23:00', ActualPieces: '81',
    },
    {
      Action: 'DEP', Station: 'MNL', FlightNo: 'PR-118', ETD: '20:10 15 Nov 26', ETA: '23:00 15 Nov 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '15 Nov 26 21:07', ActualArrivalTime: '15 Nov 26 23:00', ActualPieces: '81',
    },
    {
      Action: 'RCF', Station: 'YYZ', FlightNo: 'PR-118', ETD: '20:10 15 Nov 26', ETA: '23:00 15 Nov 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '15 Nov 26 21:07', ActualArrivalTime: '15 Nov 26 22:37', ActualPieces: '81',
    },
    {
      Action: 'DLV', Station: 'YYZ', FlightNo: 'PR-118', ETD: '20:10 15 Nov 26', ETA: '23:00 15 Nov 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '15 Nov 26 21:07', ActualArrivalTime: '15 Nov 26 22:37', ActualPieces: '81',
    },
    {
      Action: 'DEP', Station: 'ICN', FlightNo: 'PR-403', ETD: '20:30 28 Oct 26', ETA: '23:50 28 Oct 26', Origin: 'ICN', Destination: 'MNL', ActualDepTime: '28 Oct 26 20:30', ActualArrivalTime: '28 Oct 26 23:50', ActualPieces: '81',
    },
  ],
  Table4: [{ LyingDetail: '' }],
};

// 站点实际返回的外形：把上面的对象再序列化成字符串当响应体（二次编码）。
const DOUBLE_ENCODED = JSON.stringify(JSON.stringify(PAYLOAD));

test('菲航 079：二次编码的 JSON 能解两层', () => {
  const records = parse(DOUBLE_ENCODED, NOW);
  assert.equal(records.length, 1);
});

test('菲航 079：真实运单的落地口径', () => {
  const records = parse(DOUBLE_ENCODED, NOW);
  const record = records[0];
  // 分段只能来自 Table3：Table0 的订舱口径是 SEL->YTO
  assert.equal(record.flight_no, 'PR-403/PR-118');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.departure_time, '2026-10-28 20:30');
  assert.equal(record.arrival_time, '2026-11-15 22:37');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, '已交付');
  assert.equal(record.pieces, 81);
  assert.equal(record.batch_label, null);
});

test('菲航 079：全程节点按时间排序、去重', () => {
  const record = parse(DOUBLE_ENCODED, NOW)[0];
  assert.ok(Array.isArray(record.milestones));
  assert.ok(record.milestones.length > 0);
  assert.equal(record.milestones[0].time.startsWith('2026-10-28'), true);
  assert.equal(record.milestones[0].event, '已订舱');
  for (let index = 1; index < record.milestones.length; index += 1) {
    assert.ok(
      record.milestones[index - 1].time <= record.milestones[index].time,
      `里程碑未按时间排序：${record.milestones[index - 1].time} 在 ${record.milestones[index].time} 之前`,
    );
  }
  const last = record.milestones[record.milestones.length - 1];
  assert.equal(last.event, '已交付');
  assert.equal(last.flight, 'PR-118');
  assert.equal(last.desc, 'MNL→YYZ');
});

test('菲航 079：已解开的对象也能直接解析', () => {
  const record = parse(PAYLOAD, NOW)[0];
  assert.equal(record.arrival_time, '2026-11-15 22:37');
  assert.equal(record.pieces, 81);
});

test('菲航 079：没有 Table3 节点时不产出记录', () => {
  assert.deepEqual(parse({ Table0: [] }, NOW), []);
  assert.deepEqual(parse({}, NOW), []);
});

test('菲航 079：站点返回 null 表示查不到', () => {
  assert.deepEqual(parse('null', NOW), []);
  assert.deepEqual(parse('"null"', NOW), []);
});

test('菲航 079：非 JSON 内容抛 bad-json', () => {
  assert.throws(() => parse('<html>Service Unavailable</html>', NOW), (error) => {
    assert.equal(error.code, 'bad-json');
    return true;
  });
});

test('菲航 079：只有 ETD/ETA 时按计划/预计口径落地', () => {
  const payload = {
    Table3: [
      {
        Action: 'BKD', Station: 'MNL', FlightNo: 'PR-118', ETD: '19:30 30 Oct 26', ETA: '23:10 30 Oct 26', Origin: 'MNL', Destination: 'YYZ', ActualDepTime: '', ActualArrivalTime: '', ActualPieces: '7',
      },
    ],
  };
  const record = parse(payload, NOW)[0];
  assert.equal(record.departure_time, '2026-10-30 19:30');
  assert.equal(record.arrival_time, '2026-10-30 23:10');
  assert.equal(record.arrival_kind, '预计');
  assert.equal(record.pieces, 7);
});