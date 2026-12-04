import test from 'node:test';
import assert from 'node:assert/strict';

import {
  mapShipment, mapList, mapCounts, mapWebhook, mapNotification, mapAddResult,
} from '../src/panel/model.js';
import { statusInfo, arrivalOf } from '../src/panel/format.js';

const rawShipment = {
  awb: '180-65710223',
  note: null,
  source: 'watchlist',
  enabled: true,
  poll_interval_minutes: 30,
  created_at: '2026-11-17 21:30:00',
  updated_at: '2026-11-17 21:35:00',
  last_checked_at: '2026-11-17 21:35:00',
  last_success_at: '2026-11-17 21:35:00',
  next_check_at: '2026-11-17 22:05:00',
  last_error: null,
  failure_count: 0,
  airline_code: '180',
  airline_name: '大韩航空货运 Korean Air Cargo',
  status: '已交付',
  arrival_time: '2026-11-12 09:19',
  arrival_kind: '实际',
  pieces: 41,
  batch_count: 2,
  is_split: true,
  landed: true,
  source_url: 'https://cargo.koreanair.com/en/tracking',
  stopped_at: '2026-11-17 21:36:00',
  stop_reason: '已全部落地，自动停止跟踪',
  batches: [
    {
      position: 0, batch_label: '1/2', flight_no: 'KE8314', origin: 'HKG', destination: 'YYZ',
      pieces: 26, departure_time: '2026-11-11 17:24', arrival_time: '2026-11-12 09:19',
      arrival_kind: '实际', status: '已交付', source_url: 'https://cargo.koreanair.com/en/tracking',
      fetched_at: '2026-11-17 21:35:00', ok: true, error: null, raw_excerpt: null,
    },
    {
      position: 1, batch_label: '2/2', flight_no: 'KE8283', origin: 'YYZ', destination: 'YVR',
      pieces: 15, departure_time: '2026-11-12 10:00', arrival_time: '2026-11-12 12:30',
      arrival_kind: '预计', status: '运输中', fetched_at: '2026-11-17 21:35:00', ok: false, error: '无数据',
    },
  ],
  screenshots: [{ id: 's1', awb: '180-65710223', content_type: 'image/png', width: 1280, height: 900, bytes: 2048, created_at: '2026-11-17 21:35:00' }],
};

test('后端提单映射到面板形态', () => {
  const shipment = mapShipment(rawShipment);
  assert.equal(shipment.awb, '180-65710223');
  assert.equal(shipment.airlineName, '大韩航空货运 Korean Air Cargo');
  assert.equal(shipment.lastCheckedAt, '2026-11-17 21:35:00');
  assert.equal(shipment.nextCheckAt, '2026-11-17 22:05:00');
  assert.equal(shipment.arrivalKind, '实际');
  assert.equal(shipment.batchCount, 2);
  assert.equal(shipment.isSplit, true);
  assert.equal(shipment.landed, true);
  assert.equal(shipment.stopped, true);
  assert.equal(shipment.batches.length, 2);
  assert.equal(shipment.batches[0].batchLabel, '1/2');
  assert.equal(shipment.batches[0].flightNo, 'KE8314');
  assert.equal(shipment.batches[1].ok, false);
  assert.equal(shipment.screenshots[0].id, 's1');
});

test('状态与落地口径沿用 go 版语义', () => {
  const shipment = mapShipment(rawShipment);
  assert.equal(statusInfo(shipment).key, 'stopped');
  assert.deepEqual(arrivalOf(shipment), { time: '2026-11-12 09:19', kind: '实际' });

  const active = mapShipment({ ...rawShipment, stopped_at: null, landed: false, is_split: false, arrival_kind: '预计' });
  assert.equal(statusInfo(active).key, 'active');
  assert.deepEqual(arrivalOf(active), { time: '2026-11-12 09:19', kind: '实际' });

  const failed = mapShipment({ ...rawShipment, stopped_at: null, landed: false, is_split: false, last_error: '超时' });
  assert.equal(statusInfo(failed).key, 'error');
});

test('列表与统计映射', () => {
  const list = mapList({
    items: [rawShipment],
    total: 1,
    page: 1,
    page_size: 20,
    counts: { total: 1, active: 0, landed: 1, split: 1, error: 0, paused: 0, today_landed: 1 },
  });
  assert.equal(list.total, 1);
  assert.equal(list.pageSize, 20);
  assert.equal(list.items.length, 1);
  assert.equal(list.counts.todayLanded, 1);
  assert.deepEqual(mapCounts(undefined), {
    total: 0, active: 0, landed: 0, split: 0, error: 0, paused: 0, todayLanded: 0,
  });
});

test('webhook 与通知映射', () => {
  const webhook = mapWebhook({
    id: 'w1', name: '落地群', url: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=x',
    enabled: true, events: ['split'], last_sent_at: '2026-11-17 21:30:00', last_error: null,
  });
  assert.equal(webhook.name, '落地群');
  assert.deepEqual(webhook.events, ['split']);

  const notification = mapNotification({
    id: 3, awb: '180-65710223', event: 'split', webhook_name: '落地群',
    status: 'sent', attempts: 1, screenshot_id: 's1', sent_at: '2026-11-17 21:31:00',
  });
  assert.equal(notification.status, 'sent');
  assert.equal(notification.webhookName, '落地群');
  assert.equal(notification.screenshotId, 's1');
});

test('新增结果映射', () => {
  const result = mapAddResult({ added: ['888-12345678'], existing: ['777-87654321'], invalid: [{ raw: 'x', reason: 'y' }], queued: 1 });
  assert.deepEqual(result.added, ['888-12345678']);
  assert.deepEqual(result.existing, ['777-87654321']);
  assert.equal(result.invalid.length, 1);
  assert.equal(result.queued, 1);
});