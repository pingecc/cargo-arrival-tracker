import test from 'node:test';
import assert from 'node:assert/strict';

import {
  statusInfo, arrivalOf, relativeTime, countdownText, routeText, batchText,
  isSplitShipment, notificationState,
  notifyEventLabel, formatBytes, countByStatus, kindTone, shortStamp,
} from '../src/panel/format.js';

test('状态分类', () => {
  assert.equal(statusInfo({ enabled: true, landed: true }).key, 'landed');
  assert.equal(statusInfo({ enabled: true, isSplit: true }).key, 'split');
  assert.equal(statusInfo({ enabled: true, lastError: 'x' }).key, 'error');
  assert.equal(statusInfo({ enabled: true }).key, 'active');
  assert.equal(statusInfo({ enabled: false }).key, 'paused');
  assert.equal(statusInfo({ enabled: false, stoppedAt: '2026-01-01 00:00:00' }).key, 'stopped');
});

test('落地时间优先取实际', () => {
  const shipment = {
    arrivalTime: '2026-11-12 10:00',
    arrivalKind: '预计',
    batches: [
      { arrivalTime: '2026-11-12 09:00', arrivalKind: '预计' },
      { arrivalTime: '2026-11-13 11:00', arrivalKind: '实际' },
    ],
  };
  assert.deepEqual(arrivalOf(shipment), { time: '2026-11-13 11:00', kind: '实际' });
});

test('没有实际时取最晚的预计', () => {
  const shipment = {
    batches: [
      { arrivalTime: '2026-11-12 09:00', arrivalKind: '预计' },
      { arrivalTime: '2026-11-13 11:00', arrivalKind: '计划' },
    ],
  };
  assert.deepEqual(arrivalOf(shipment), { time: '2026-11-13 11:00', kind: '计划' });
});

test('相对时间', () => {
  const now = new Date(2026, 10, 13, 12, 0, 0);
  assert.equal(relativeTime('2026-11-13 11:58:00', now), '2 分钟前');
  assert.equal(relativeTime('2026-11-13 09:00:00', now), '3 小时前');
  assert.equal(relativeTime('2026-11-12 09:00:00', now), '昨天');
  assert.equal(relativeTime('2026-11-10 09:00:00', now), '3 天前');
  assert.equal(relativeTime('', now), '—');
});

test('复查倒计时', () => {
  const now = new Date(2026, 10, 13, 12, 0, 0);
  assert.equal(countdownText('2026-11-13 12:30:00', now), '30 分钟后');
  assert.equal(countdownText('2026-11-13 11:00:00', now), '即将');
});

test('杂项格式化', () => {
  assert.equal(routeText('HKG', 'YYZ'), 'HKG → YYZ');
  assert.equal(routeText('', ''), '—');
  assert.equal(batchText(1, false), '整票');
  assert.equal(batchText(2, true), '2 批');
  assert.equal(notifyEventLabel('landed'), '全部落地');
  assert.equal(formatBytes(2048), '2 KB');
  assert.equal(shortStamp('2026-11-13 14:05:00'), '11-13 14:05');
  assert.equal(kindTone('实际'), 'ok');
  assert.equal(kindTone('预计'), 'warn');
});

test('按状态计数', () => {
  const counts = countByStatus([
    { enabled: true, landed: true },
    { enabled: true, isSplit: true },
    { enabled: true, lastError: 'x' },
    { enabled: true },
    { enabled: false },
  ]);
  assert.equal(counts.total, 5);
  assert.equal(counts.landed, 1);
  assert.equal(counts.split, 1);
  assert.equal(counts.error, 1);
  assert.equal(counts.active, 1);
  assert.equal(counts.paused, 1);
});
test('split shipment detection (stopped shipments included)', () => {
  assert.equal(isSplitShipment({ isSplit: true, stoppedAt: '2026-12-01 10:00:00' }), true);
  assert.equal(isSplitShipment({ isSplit: false, batchCount: 2 }), true);
  assert.equal(isSplitShipment({ isSplit: false, batchCount: 1 }), false);
  assert.equal(isSplitShipment({ isSplit: false, batchCount: 0 }), false);
  assert.equal(isSplitShipment(null), false);
});


test('notification state for split/landed', () => {
  const shipment = { notifications: [
    { id: 1, event: 'split', status: 'sent', sent_at: '2026-12-02 17:00:00', webhook_name: '群A' },
    { id: 2, event: 'split', status: 'failed', error: 'timeout' },
  ] };
  const state = notificationState(shipment, 'split');
  assert.equal(state.key, 'failed');
  assert.equal(state.label, '通知失败');
  assert.equal(notificationState(shipment, 'landed').key, 'none');
  assert.equal(notificationState({ notifications: [{ id: 3, event: 'split', status: 'sent', sent_at: 'x' }] }, 'split').key, 'sent');
});

