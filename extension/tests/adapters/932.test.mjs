import test from 'node:test';
import assert from 'node:assert/strict';

import { loadAdapter } from './harness.mjs';

// 夹具全部来自 Go 版 internal/adapters/virgin_test.go 的真实报文：
//   virginRealOrderJSON   932-78904291 订单详情（2026-11-20 实测）
//   virginRealSearchJSON  同一运单的检索摘要（includeItinerary=true）
//   virginSplitOrderJSON  932-78915966 分批（84 件 11-21 / 72 件 11-23）
//   virginNoRecordJSON    932-99999999 的 404 BOOKING_NOT_FOUND

const NOW = new Date('2026-11-20T14:00:00');

const virginRealOrderJSON = `{
  "status": "success",
  "data": {
    "orderNumber": "1794357545251",
    "orderStatus": {"code": "C", "description": "Your order is confirmed"},
    "orderItems": {"orderItem": [{
      "orderSource": "WEB",
      "productInfo": {"airCapacity": {
        "documentInfo": {"documentNumber": "78904291", "documentPrefix": "932", "documentType": "AWB"},
        "origin": {"code": "ICN", "name": "SEOUL"},
        "destination": {"code": "YYZ", "name": "TORONTO"},
        "pickupDrop": {"type": "A2A"},
        "routes": [{"routingNumber": 1, "apt1": "ICN", "carrier1": "VS", "apt2": "LHR",
                    "carrier2": "VS", "apt20": "YYZ"}],
        "cargoInfo": {"cargoType": "AWB", "cargoCategory": "F",
          "goodsDescription": "LADYS BAG PHONE",
          "quantityInfo": [{"piece": 81, "weight": {"value": 566, "unit": {"code": "K"}},
                            "volume": {"value": 3.42, "unit": {"code": "CM"}}}]},
        "offerItinerary": {"journeyTime": "67 Hour(s) 40 Minute(s)", "itinerary": [
          {"boardPoint": {"code": "ICN", "description": "SEOUL"},
           "offPoint": {"code": "LHR", "description": "LONDON"},
           "transportInfo": {"carrier": "VS", "number": "0209", "origin": "ICN",
                             "destination": "LHR", "date": "2026-11-12 00:00:00"},
           "departureDateTimeLocal": {"schedule": "2026-11-12 13:25:00",
                                      "estimated": "2026-11-12 13:25:00",
                                      "actual": "2026-11-12 13:09:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-12 18:55:00",
                                    "estimated": "2026-11-12 18:56:00",
                                    "actual": "2026-11-12 19:02:00"},
           "legNumber": 1, "quantity": {"piece": 81, "weight": {"value": 566, "unit": {"code": "K"}}},
           "movementStatus": {"code": "RCF"}},
          {"boardPoint": {"code": "LHR", "description": "LONDON"},
           "offPoint": {"code": "YYZ", "description": "TORONTO"},
           "transportInfo": {"carrier": "VS", "number": "0147", "origin": "LHR",
                             "destination": "YYZ", "date": "2026-11-14 00:00:00"},
           "departureDateTimeLocal": {"schedule": "2026-11-14 16:10:00",
                                      "estimated": "2026-11-14 16:10:00",
                                      "actual": "2026-11-14 16:10:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-14 19:05:00",
                                    "estimated": "2026-11-14 18:28:00",
                                    "actual": "2026-11-14 18:38:00"},
           "legNumber": 2, "quantity": {"piece": 81, "weight": {"value": 566, "unit": {"code": "K"}}},
           "movementStatus": {"code": "RCF"}}]}
      }},
      "fulfillmentInfo": {
        "documentInfo": {"awbInfo": [{"documentNumber": "78904291", "documentPrefix": "932",
                                      "participant": [], "hawbInfo": []}]},
        "serviceInfo": {"milestone": [
          {"code": {"code": "DLV", "description": "Delivered to the Consignee"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-15 10:21:00", "achievedUTC": 1794756060000},
           "latestMilestone": true, "id": 10976480, "importStatusMessage": "Shipment is Delivered"},
          {"code": {"code": "AWD", "description": "AWB Documentation has been delivered to the Consignee"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-15 10:21:00", "achievedUTC": 1794756060000},
           "latestMilestone": false, "id": 10976479},
          {"code": {"code": "NFD", "description": "Agent has been Notified of arrival of Shipment at YYZ "},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-14 20:00:00", "achievedUTC": 1794704400000},
           "latestMilestone": false, "id": 10975448},
          {"code": {"code": "RCF", "description": "Received at YYZ from Flight No. VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-14 20:00:00", "achievedUTC": 1794704400000},
           "latestMilestone": false, "id": 46683518,
           "statusData": {"itinerary": {"boardPoint": {"code": "LHR", "description": "LONDON HEATHROW"},
             "offPoint": {"code": "YYZ", "description": "PEARSON INTL."},
             "transportInfo": {"carrier": "VS", "number": "0147"},
             "departureDateTimeLocal": {"schedule": "2026-11-14 16:10:00",
                                        "estimated": "2026-11-14 16:10:00",
                                        "actual": "2026-11-14 16:10:00"},
             "arrivalDateTimeLocal": {"schedule": "2026-11-14 19:05:00",
                                      "estimated": "2026-11-14 18:28:00",
                                      "actual": "2026-11-14 18:38:00"}},
             "quantity": {"piece": 81}}},
          {"code": {"code": "ARR", "description": "Arrived at YYZ on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-14 18:38:15", "achievedUTC": 1794699495000},
           "latestMilestone": false, "id": 46683174,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"boardPoint": {"code": "LHR", "description": "LONDON HEATHROW"},
             "offPoint": {"code": "YYZ", "description": "PEARSON INTL."},
             "transportInfo": {"carrier": "VS", "number": "0147"}},
             "quantity": {"piece": 81}}},
          {"code": {"code": "DEP", "description": "Departed to YYZ on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-14 16:10:00", "achievedUTC": 1794672600000},
           "latestMilestone": false, "id": 46680652,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0147"}}}},
          {"code": {"code": "MAN", "description": "Manifested on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-14 14:01:00", "achievedUTC": 1794664860000},
           "latestMilestone": false, "id": 46679658,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0147"}}}},
          {"code": {"code": "RCF", "description": "Received at LHR from Flight No. VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-12 23:17:00", "achievedUTC": 1794525420000},
           "latestMilestone": false, "id": 46664347,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "ARR", "description": "Arrived at LHR on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-12 19:02:06", "achievedUTC": 1794510126000},
           "latestMilestone": false, "id": 46662251,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "DEP", "description": "Departed to LHR on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "LHR"},
           "statusDate": {"achieved": "2026-11-12 07:41:01", "achievedUTC": 1794469261000},
           "latestMilestone": false, "id": 46653556,
           "delayOntime": {"code": "O", "description": "On Time"},
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "MAN", "description": "Manifested on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-12 22:54:00", "achievedUTC": 1794491640000},
           "latestMilestone": false, "id": 46651723,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "BKD", "description": "Booked on Flight VS-0209, 12 Nov 2026, ICN-LHR"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-11 21:19:09", "achievedUTC": 1794399549000},
           "latestMilestone": false, "id": 46645657,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0209"}}}},
          {"code": {"code": "RCS", "description": "Ready for Carriage at ICN"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-11 20:47:11", "achievedUTC": 1794397631000},
           "latestMilestone": false, "id": 10967414},
          {"code": {"code": "BKD", "description": "Booked on Flight VS-0147, 14 Nov 2026, LHR-YYZ"},
           "station": {"code": "ICN"},
           "statusDate": {"achieved": "2026-11-11 20:47:26", "achievedUTC": 1794397646000},
           "latestMilestone": false, "id": 46643271,
           "statusData": {"itinerary": {"transportInfo": {"carrier": "VS", "number": "0147"}}}}
        ]}
      },
      "reference": {"orderNumber": "1794357545251", "bookingReferenceNumber": "7591120",
                    "jobReferenceNumber": "6525777", "awbReferenceNumber": "5033283"},
      "status": {"cancelled": false, "completed": true, "voided": false}
    }]}
  }
}`;

const virginRealSearchJSON = `{
  "data": {
    "order": [{
      "orderNumber": "1794357545251",
      "orderStatus": {"code": "C", "description": "Your order is confirmed"},
      "orderItems": {"orderItem": [{
        "productInfo": {"airCapacity": {
          "documentInfo": {"documentNumber": "78904291", "documentPrefix": "932", "documentType": "AWB"},
          "origin": {"code": "ICN", "name": "SEOUL"},
          "destination": {"code": "YYZ", "name": "TORONTO"},
          "routes": [],
          "offerItinerary": {"itinerary": [
            {"boardPoint": {"code": "ICN"}, "offPoint": {"code": "LHR"},
             "transportInfo": {"carrier": "VS", "number": "0209"},
             "departureDateTimeLocal": {"schedule": "2026-11-12 13:25:00"},
             "arrivalDateTimeLocal": {"schedule": "2026-11-12 18:55:00"},
             "legNumber": 1},
            {"boardPoint": {"code": "LHR"}, "offPoint": {"code": "YYZ"},
             "transportInfo": {"carrier": "VS", "number": "0147"},
             "departureDateTimeLocal": {"schedule": "2026-11-14 16:10:00"},
             "arrivalDateTimeLocal": {"schedule": "2026-11-14 19:05:00"},
             "legNumber": 2}]}
        }},
        "fulfillmentInfo": {"serviceInfo": {"milestone": [
          {"code": {"code": "DLV", "description": "Delivered to the Consignee"},
           "station": {"code": "YYZ"},
           "statusDate": {"achieved": "2026-11-15 10:21:00"},
           "latestMilestone": true}
        ]}},
        "reference": {"bookingReferenceNumber": "7591120", "jobReferenceNumber": "6525777"},
        "status": {"completed": true}
      }]}
    }],
    "pageInfo": {"pageNumber": 1, "totalCount": 1, "pageSize": 10, "totalElements": 1}
  },
  "status": "success"
}`;

const virginSplitOrderJSON = `{
  "status": "success",
  "data": {
    "orderNumber": "1794543139266",
    "orderStatus": {"code": "C", "description": "Your order is confirmed"},
    "orderItems": {"orderItem": [{
      "productInfo": {"airCapacity": {
        "documentInfo": {"documentNumber": "78915966", "documentPrefix": "932", "documentType": "AWB"},
        "origin": {"code": "ICN", "name": "SEOUL"},
        "destination": {"code": "YYZ", "name": "TORONTO"},
        "cargoInfo": {"cargoType": "AWB", "cargoCategory": "F",
          "quantityInfo": [{"piece": 156, "weight": {"value": 1560, "unit": {"code": "K"}}}]},
        "offerItinerary": {"itinerary": [
          {"boardPoint": {"code": "ICN"}, "offPoint": {"code": "LHR"},
           "transportInfo": {"carrier": "VS", "number": "0209", "origin": "ICN", "destination": "LHR"},
           "departureDateTimeLocal": {"schedule": "2026-11-17 13:25:00", "actual": "2026-11-17 13:38:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-17 18:55:00", "actual": "2026-11-17 18:48:00"},
           "legNumber": 1, "quantity": {"piece": 156}},
          {"boardPoint": {"code": "LHR"}, "offPoint": {"code": "YYZ"},
           "transportInfo": {"carrier": "VS", "number": "0147", "origin": "LHR", "destination": "YYZ"},
           "departureDateTimeLocal": {"schedule": "2026-11-21 16:10:00", "actual": "2026-11-21 16:05:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-21 19:05:00", "actual": "2026-11-21 18:49:00"},
           "legNumber": 2, "quantity": {"piece": 84}},
          {"boardPoint": {"code": "LHR"}, "offPoint": {"code": "YYZ"},
           "transportInfo": {"carrier": "VS", "number": "0147", "origin": "LHR", "destination": "YYZ"},
           "departureDateTimeLocal": {"schedule": "2026-11-23 16:10:00", "actual": "2026-11-23 16:16:00"},
           "arrivalDateTimeLocal": {"schedule": "2026-11-23 19:05:00", "actual": "2026-11-23 19:23:00"},
           "legNumber": 3, "quantity": {"piece": 72}}
        ]}
      }},
      "fulfillmentInfo": {"serviceInfo": {"milestone": []}},
      "reference": {"orderNumber": "1794543139266", "bookingReferenceNumber": "7595566",
                    "jobReferenceNumber": "6530217", "awbReferenceNumber": "7465395"},
      "status": {"completed": true}
    }]}
  }
}`;

const virginNoRecordJSON = `{"errors":[{"error_code":"BOOKING_NOT_FOUND",
  "error_message":"There is no matching result found for your shipment reference.",
  "display_message":"There is no matching result found for your shipment reference."}]}`;

const detail = () => JSON.parse(virginRealOrderJSON);
const detailItem = () => detail().data.orderItems.orderItem[0];

const adapter = await loadAdapter('../../src/page/airlines/932-virgin.js', '932');

test('维珍 932：真实订单详情聚合成一行', () => {
  const records = adapter.parse(detail(), NOW);
  assert.equal(records.length, 1);
  const record = records[0];

  assert.equal(record.flight_no, 'VS0209/VS0147');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.destination, 'YYZ', '取最深一段的终点，不是 LHR');
  assert.equal(record.departure_time, '2026-11-12 13:09');
  assert.equal(record.arrival_time, '2026-11-14 18:38');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.status, 'Delivered to the Consignee');
  assert.equal(record.pieces, 81);
  assert.equal(record.batch_label, null);
  assert.equal(record.milestones, undefined, 'README §3：里程碑只有 112/784 需要');
});

test('维珍 932：检索摘要（只有计划时刻）标「计划」', () => {
  const records = adapter.parse(JSON.parse(virginRealSearchJSON), NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.flight_no, 'VS0209/VS0147');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.arrival_time, '2026-11-14 19:05');
  assert.equal(record.arrival_kind, '计划');
  assert.equal(record.departure_time, '2026-11-12 13:25');
  assert.equal(record.status, 'Delivered to the Consignee');
});

test('维珍 932：落地口径 实际 > 预计 > 计划', () => {
  const expected = detail();
  expected.data.orderItems.orderItem[0]
    .productInfo.airCapacity.offerItinerary.itinerary[1].arrivalDateTimeLocal = {
      schedule: '2026-11-14 19:05:00', estimated: '2026-11-14 18:28:00', actual: '',
    };
  assert.equal(adapter.parse(expected, NOW)[0].arrival_time, '2026-11-14 18:28');
  assert.equal(adapter.parse(expected, NOW)[0].arrival_kind, '预计');

  const scheduled = detail();
  scheduled.data.orderItems.orderItem[0]
    .productInfo.airCapacity.offerItinerary.itinerary[1].arrivalDateTimeLocal = {
      schedule: '2026-11-14 19:05:00',
    };
  assert.equal(adapter.parse(scheduled, NOW)[0].arrival_time, '2026-11-14 19:05');
  assert.equal(adapter.parse(scheduled, NOW)[0].arrival_kind, '计划');

  // 0000-00-00 占位值视为没有时刻
  const placeholder = detail();
  placeholder.data.orderItems.orderItem[0]
    .productInfo.airCapacity.offerItinerary.itinerary[1].arrivalDateTimeLocal = {
      schedule: '0000-00-00 00:00:00', estimated: '0000-00-00 00:00:00', actual: '0000-00-00 00:00:00',
    };
  const record = adapter.parse(placeholder, NOW)[0];
  assert.equal(record.arrival_time, null);
  assert.equal(record.arrival_kind, null);
});

test('维珍 932：中转段没时刻时不拿 LHR 的到达冒充落地', () => {
  const payload = detail();
  payload.data.orderItems.orderItem[0]
    .productInfo.airCapacity.offerItinerary.itinerary[1].arrivalDateTimeLocal = {};
  const record = adapter.parse(payload, NOW)[0];
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.arrival_time, null);
  assert.equal(record.departure_time, '2026-11-12 13:09');
});

test('维珍 932：航段乱序（无 legNumber）仍按航段链排深度', () => {
  const payload = detail();
  const itinerary = payload.data.orderItems.orderItem[0].productInfo.airCapacity.offerItinerary.itinerary;
  const shuffled = [itinerary[1], itinerary[0]].map((leg) => ({ ...leg, legNumber: 0 }));
  payload.data.orderItems.orderItem[0].productInfo.airCapacity.offerItinerary.itinerary = shuffled;

  const record = adapter.parse(payload, NOW)[0];
  assert.equal(record.flight_no, 'VS0209/VS0147');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.arrival_time, '2026-11-14 18:38');
});

test('维珍 932：多段都到目的站 = 每段一批', () => {
  const records = adapter.parse(JSON.parse(virginSplitOrderJSON), NOW);
  assert.equal(records.length, 2);

  const [first, second] = records;
  assert.equal(first.batch_label, '1/2');
  assert.equal(first.flight_no, 'VS0209/VS0147');
  assert.equal(first.origin, 'ICN');
  assert.equal(first.destination, 'YYZ');
  assert.equal(first.departure_time, '2026-11-17 13:38');
  assert.equal(first.arrival_time, '2026-11-21 18:49');
  assert.equal(first.arrival_kind, '实际');
  assert.equal(first.pieces, 84);
  assert.equal(first.status, 'Your order is confirmed');

  assert.equal(second.batch_label, '2/2');
  assert.equal(second.arrival_time, '2026-11-23 19:23');
  assert.equal(second.arrival_kind, '实际');
  assert.equal(second.pieces, 72);
  assert.equal(first.pieces + second.pieces, 156);
});

test('维珍 932：没有 offerItinerary 时用里程碑自带航段反推', () => {
  const payload = detail();
  delete payload.data.orderItems.orderItem[0].productInfo.airCapacity.offerItinerary;
  const record = adapter.parse(payload, NOW)[0];
  assert.equal(record.flight_no, 'VS0209/VS0147');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.arrival_time, '2026-11-14 18:38');
});

test('维珍 932：只有 routes 时按航点兜底', () => {
  const item = {
    productInfo: {
      airCapacity: {
        documentInfo: { documentPrefix: '932', documentNumber: '78904291' },
        origin: { code: 'ICN' },
        destination: { code: 'YYZ' },
        routes: [{ routingNumber: 1, apt1: 'ICN', carrier1: 'VS', apt2: 'LHR', carrier2: 'VS', apt20: 'YYZ' }],
      },
    },
    fulfillmentInfo: {
      serviceInfo: {
        milestone: [{
          code: { code: 'RCS', description: 'Ready for Carriage at ICN' },
          station: { code: 'ICN' },
          statusDate: { achieved: '2026-11-11 20:47:11' },
        }],
      },
    },
  };
  const records = adapter.parse(item, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].origin, 'ICN');
  assert.equal(records[0].destination, 'YYZ');
});

test('维珍 932：完全没有航段时退回事件推起降', () => {
  const payload = detail();
  const item = payload.data.orderItems.orderItem[0];
  delete item.productInfo.airCapacity.offerItinerary;
  delete item.productInfo.airCapacity.routes;
  for (const event of item.fulfillmentInfo.serviceInfo.milestone) {
    if (event.statusData) delete event.statusData.itinerary;
  }

  const records = adapter.parse(payload, NOW);
  assert.equal(records.length, 1);
  const record = records[0];
  assert.equal(record.departure_time, '2026-11-12 07:41');
  assert.equal(record.arrival_time, '2026-11-14 18:38');
  assert.equal(record.arrival_kind, '实际');
  assert.equal(record.destination, 'YYZ');
  assert.equal(record.origin, 'ICN');
  assert.equal(record.pieces, 81);
});

test('维珍 932：同一运单挂着取消单时优先有效条目', () => {
  const item = detailItem();
  const payload = {
    data: {
      order: [
        {
          orderNumber: 'CANCELLED-ORDER',
          orderStatus: { description: 'Your order is cancelled' },
          orderItems: { orderItem: [{ ...JSON.parse(JSON.stringify(item)), status: { cancelled: true } }] },
        },
        {
          orderNumber: '1794357545251',
          orderStatus: { code: 'C', description: 'Your order is confirmed' },
          orderItems: { orderItem: [{ ...JSON.parse(JSON.stringify(item)), status: { cancelled: false } }] },
        },
      ],
    },
  };
  const records = adapter.parse(payload, NOW);
  assert.equal(records.length, 1);
  assert.equal(records[0].status, 'Delivered to the Consignee');
  assert.equal(records[0].arrival_time, '2026-11-14 18:38');
});

test('维珍 932：无记录 / 空报文返回空数组', () => {
  assert.deepEqual(adapter.parse(JSON.parse(virginNoRecordJSON), NOW), []);
  assert.deepEqual(adapter.parse({}, NOW), []);
  assert.deepEqual(adapter.parse(null, NOW), []);
});

test('维珍 932：注册信息与 catalog 一致', () => {
  assert.equal(adapter.code, '932');
  assert.equal(adapter.name, '维珍大西洋货运 Virgin Atlantic Cargo');
  assert.equal(
    adapter.page,
    'https://myvs.virginatlanticcargo.com/app/offerandorder/#/shipments/list?type=D&values={code}{serial}',
  );
  assert.equal(adapter.timeout, 180000);
  assert.equal(typeof adapter.run, 'function');
  assert.equal(typeof adapter.parse, 'function');
});