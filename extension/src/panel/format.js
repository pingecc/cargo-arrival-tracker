// 面板的纯展示逻辑（不碰 DOM，方便单测）。
//
// 口径与 Web 工作台一致：
//   - 落地时间「实际 > 预计 > 计划」，没实际落地就显示预计（再没有显示计划）；
//   - 提单状态分 在跟 / 分批 / 已落地 / 异常 / 暂停 / 已停止。

export const KIND_TONES = { 实际: 'ok', 预计: 'warn', 计划: 'muted' };

export function mask(value, fallback = '—') {
  const text = value === null || value === undefined ? '' : String(value).trim();
  return text || fallback;
}

export function kindLabel(kind) {
  const text = mask(kind, '');
  return text;
}

export function kindTone(kind) {
  return KIND_TONES[mask(kind, '')] || 'muted';
}

export function routeText(origin, destination) {
  const from = mask(origin, '');
  const to = mask(destination, '');
  if (!from && !to) return '—';
  return `${from || '?'} → ${to || '?'}`;
}

export function flightText(flightNo) {
  return mask(flightNo, '待定');
}

export function batchText(batchCount, isSplit) {
  const count = Number(batchCount) || 0;
  if (count <= 1) return isSplit ? '分批' : '整票';
  return `${count} 批`;
}

/** 是否是分批票（后端 is_split 或批次号大于 1 都算；停止跟踪后同样要显示）。 */
export function isSplitShipment(shipment) {
  if (!shipment) return false;
  return Boolean(shipment.isSplit) || (Number(shipment.batchCount) || 0) > 1;
}

/** 某事件的最新一条企微通知（sent / pending / failed / null）。 */
export function latestNotification(shipment, event) {
  const list = (shipment?.notifications ?? []).filter((item) => item.event === event);
  if (!list.length) return null;
  return list.reduce((best, item) => (Number(item.id) || 0) > (Number(best.id) || 0) ? item : best, list[0]);
}

/** 通知状态文案（列表/详情共用）。 */
export function notificationState(shipment, event = 'split') {
  const latest = latestNotification(shipment, event);
  if (!latest) return { key: 'none', label: '未通知', at: '', detail: '' };
  if (latest.status === 'sent') {
    return { key: 'sent', label: '已通知', at: latest.sentAt || latest.createdAt || '', detail: latest.webhookName || '' };
  }
  if (latest.status === 'pending' || latest.status === 'retry') {
    return { key: 'pending', label: '通知中', at: latest.createdAt || '', detail: '' };
  }
  return { key: 'failed', label: '通知失败', at: latest.createdAt || '', detail: latest.error || '' };
}

/** 提单状态（与后台 store.statusOf 保持一致）。 */
export function statusInfo(shipment) {
  if (!shipment) return { key: 'unknown', label: '未知', tone: 'muted' };
  // 后端自动停止时只写 stopped_at，enabled 仍是 true
  if (shipment.stoppedAt || shipment.stopped) {
    return { key: 'stopped', label: '已停止', tone: 'muted', hint: shipment.stopReason || '' };
  }
  if (!shipment.enabled) return { key: 'paused', label: '已暂停', tone: 'muted' };
  if (shipment.landed) return { key: 'landed', label: '已落地', tone: 'ok' };
  if (shipment.isSplit) return { key: 'split', label: '分批', tone: 'violet' };
  if (shipment.lastError) return { key: 'error', label: '异常', tone: 'danger' };
  return { key: 'active', label: '在跟', tone: 'info' };
}

/** 一行里展示的落地信息：时间和口径必须来自同一条 batch。 */
export function arrivalOf(shipment) {
  if (!shipment) return { time: '', kind: '' };
  const batches = shipment.batches ?? [];
  if (!batches.length) {
    return { time: shipment.arrivalTime || '', kind: shipment.arrivalKind || '' };
  }
  let best = { time: '', kind: '' };
  let bestActual = { time: '', kind: '' };
  for (const batch of batches) {
    if (!batch?.arrivalTime) continue;
    if (batch.arrivalTime > best.time) best = { time: batch.arrivalTime, kind: batch.arrivalKind || '' };
    if (batch.arrivalKind === '实际' && batch.arrivalTime > bestActual.time) {
      bestActual = { time: batch.arrivalTime, kind: '实际' };
    }
  }
  if (bestActual.time) return bestActual;
  if (best.time) return best;
  return { time: shipment.arrivalTime || '', kind: shipment.arrivalKind || '' };
}

export function relativeTime(stamp, now = new Date()) {
  const text = mask(stamp, '');
  if (!text) return '—';
  const match = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?$/.exec(text);
  if (!match) return text;
  const date = new Date(+match[1], +match[2] - 1, +match[3], +match[4], +match[5], +(match[6] ?? 0));
  const diff = now.getTime() - date.getTime();
  if (diff < 0) return shortStamp(text);
  const minutes = Math.floor(diff / 60000);
  if (minutes < 1) return '刚刚';
  if (minutes < 60) return `${minutes} 分钟前`;
  const hours = Math.floor(minutes / 60);
  if (hours < 24 && date.getDate() === now.getDate()) return `${hours} 小时前`;
  const days = Math.floor(diff / 86400000);
  if (days === 0) return `${hours} 小时前`;
  if (days === 1) return '昨天';
  if (days < 7) return `${days} 天前`;
  return shortStamp(text);
}

export function shortStamp(stamp) {
  const text = mask(stamp, '');
  const match = /^\d{4}-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})/.exec(text);
  if (!match) return text;
  return `${match[1]}-${match[2]} ${match[3]}:${match[4]}`;
}

/** 距离下次复查还有多久（已到期返回「即将」）。 */
export function countdownText(stamp, now = new Date()) {
  const text = mask(stamp, '');
  if (!text) return '—';
  const match = /^(\d{4})-(\d{2})-(\d{2})[ T](\d{2}):(\d{2})(?::(\d{2}))?$/.exec(text);
  if (!match) return text;
  const date = new Date(+match[1], +match[2] - 1, +match[3], +match[4], +match[5], +(match[6] ?? 0));
  const diff = date.getTime() - now.getTime();
  if (diff <= 0) return '即将';
  const minutes = Math.ceil(diff / 60000);
  if (minutes < 60) return `${minutes} 分钟后`;
  const hours = Math.round(minutes / 60);
  return `${hours} 小时后`;
}

export const NOTIFY_EVENT_LABELS = {
  split: '分批落地',
  landed: '全部落地',
  test: '测试消息',
};

export function notifyEventLabel(event) {
  return NOTIFY_EVENT_LABELS[mask(event, '')] || mask(event);
}

export function notificationTone(status) {
  if (status === 'sent') return 'ok';
  if (status === 'failed') return 'danger';
  return 'warn';
}

export function notificationStatusLabel(status) {
  if (status === 'sent') return '已发送';
  if (status === 'failed') return '发送失败';
  return '待发送';
}

export function formatBytes(bytes) {
  const value = Number(bytes) || 0;
  if (value < 1024) return `${value} B`;
  if (value < 1024 * 1024) return `${(value / 1024).toFixed(0)} KB`;
  return `${(value / 1024 / 1024).toFixed(1)} MB`;
}

/** 一句话概括一条提单（给 toast / 通知用）。 */
export function shipmentSummaryLine(shipment) {
  if (!shipment) return '';
  const arrival = arrivalOf(shipment);
  const parts = [shipment.awb];
  if (shipment.airlineName) parts.push(shipment.airlineName);
  if (arrival.time) parts.push(`${arrival.kind || ''}${arrival.time}`);
  return parts.join(' · ');
}

export function countByStatus(shipments) {
  const counts = { total: 0, active: 0, landed: 0, split: 0, error: 0, paused: 0, stopped: 0 };
  for (const shipment of shipments ?? []) {
    counts.total += 1;
    const { key } = statusInfo(shipment);
    if (key === 'active') counts.active += 1;
    else if (key === 'landed') counts.landed += 1;
    else if (key === 'split') counts.split += 1;
    else if (key === 'error') counts.error += 1;
    else if (key === 'paused') counts.paused += 1;
    else if (key === 'stopped') counts.stopped += 1;
  }
  return counts;
}