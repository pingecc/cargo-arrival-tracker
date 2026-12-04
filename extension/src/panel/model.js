// 后端 JSON（snake_case）-> 面板内部形态（camelCase）。
//
// 面板的展示逻辑（format.js）和详情抽屉都按同一套字段名写，转换集中在这里，
// 后端字段变化时只需要改这一个文件。

function text(value) {
  return value === null || value === undefined ? null : String(value);
}

function num(value) {
  return typeof value === 'number' && Number.isFinite(value) ? value : null;
}

export function mapBatch(raw) {
  return {
    position: num(raw?.position) ?? 0,
    batchLabel: text(raw?.batch_label),
    flightNo: text(raw?.flight_no),
    origin: text(raw?.origin),
    destination: text(raw?.destination),
    pieces: num(raw?.pieces),
    departureTime: text(raw?.departure_time),
    arrivalTime: text(raw?.arrival_time),
    arrivalKind: text(raw?.arrival_kind),
    status: text(raw?.status),
    sourceUrl: text(raw?.source_url),
    fetchedAt: text(raw?.fetched_at) ?? '',
    ok: raw?.ok !== false,
    error: text(raw?.error),
    rawExcerpt: text(raw?.raw_excerpt),
    milestones: Array.isArray(raw?.milestones) ? raw.milestones : [],
  };
}

export function mapScreenshot(raw) {
  return {
    id: String(raw?.id ?? ''),
    awb: text(raw?.awb),
    contentType: text(raw?.content_type) ?? 'image/jpeg',
    width: num(raw?.width) ?? 0,
    height: num(raw?.height) ?? 0,
    bytes: num(raw?.bytes) ?? 0,
    createdAt: text(raw?.created_at) ?? '',
    error: text(raw?.error),
  };
}

export function mapShipment(raw) {
  if (!raw) return null;
  return {
    awb: String(raw.awb ?? ''),
    note: text(raw.note),
    source: text(raw.source) ?? '',
    enabled: raw.enabled !== false,
    pollIntervalMinutes: num(raw.poll_interval_minutes) ?? 0,
    createdAt: text(raw.created_at),
    updatedAt: text(raw.updated_at),
    lastCheckedAt: text(raw.last_checked_at),
    lastSuccessAt: text(raw.last_success_at),
    nextCheckAt: text(raw.next_check_at),
    lastError: text(raw.last_error),
    failureCount: num(raw.failure_count) ?? 0,
    airlineCode: text(raw.airline_code),
    airlineName: text(raw.airline_name),
    status: text(raw.status),
    arrivalTime: text(raw.arrival_time),
    arrivalKind: text(raw.arrival_kind),
    pieces: num(raw.pieces),
    batchCount: num(raw.batch_count) ?? 0,
    isSplit: Boolean(raw.is_split),
    landed: Boolean(raw.landed),
    sourceUrl: text(raw.source_url),
    lastNotifiedAt: text(raw.last_notified_at),
    stoppedAt: text(raw.stopped_at),
    stopReason: text(raw.stop_reason),
    stopped: Boolean(raw.stopped_at),
    checking: Boolean(raw.checking),
    batches: (raw.batches ?? []).map(mapBatch),
    screenshots: (raw.screenshots ?? []).map(mapScreenshot),
    notifications: (raw.notifications ?? []).map(mapNotification),
  };
}

export function mapCounts(raw) {
  return {
    total: num(raw?.total) ?? 0,
    active: num(raw?.active) ?? 0,
    landed: num(raw?.landed) ?? 0,
    split: num(raw?.split) ?? 0,
    error: num(raw?.error) ?? 0,
    paused: num(raw?.paused) ?? 0,
    todayLanded: num(raw?.today_landed) ?? 0,
  };
}

export function mapList(raw) {
  return {
    items: (raw?.items ?? []).map(mapShipment),
    total: num(raw?.total) ?? 0,
    page: num(raw?.page) ?? 1,
    pageSize: num(raw?.page_size) ?? 20,
    counts: mapCounts(raw?.counts),
  };
}

export function mapSummary(raw) {
  return {
    counts: mapCounts(raw?.counts),
    tracking: {
      enabled: Boolean(raw?.tracking?.enabled),
      intervalMinutes: num(raw?.tracking?.interval_minutes) ?? 0,
      running: Boolean(raw?.tracking?.running),
      lastTickAt: text(raw?.tracking?.last_tick_at),
      queue: num(raw?.tracking?.queue) ?? 0,
      inFlight: num(raw?.tracking?.in_flight) ?? 0,
    },
    webhooks: {
      total: num(raw?.webhooks?.total) ?? 0,
      enabled: num(raw?.webhooks?.enabled) ?? 0,
    },
    capture: raw?.capture ?? null,
  };
}

export function mapWebhook(raw) {
  return {
    id: String(raw?.id ?? ''),
    name: text(raw?.name) ?? '',
    url: text(raw?.url) ?? '',
    enabled: raw?.enabled !== false,
    events: Array.isArray(raw?.events) ? raw.events : [],
    createdAt: text(raw?.created_at),
    updatedAt: text(raw?.updated_at),
    lastSentAt: text(raw?.last_sent_at),
    lastError: text(raw?.last_error),
  };
}

export function mapNotification(raw) {
  return {
    id: num(raw?.id) ?? 0,
    awb: text(raw?.awb) ?? '',
    event: text(raw?.event) ?? '',
    webhookId: text(raw?.webhook_id),
    webhookName: text(raw?.webhook_name),
    fingerprint: text(raw?.fingerprint),
    status: text(raw?.status) ?? 'pending',
    attempts: num(raw?.attempts) ?? 0,
    error: text(raw?.error),
    screenshotError: text(raw?.screenshot_error),
    message: text(raw?.message),
    screenshotId: text(raw?.screenshot_id),
    createdAt: text(raw?.created_at),
    sentAt: text(raw?.sent_at),
  };
}

/** 新增结果（后端 /api/workbench/shipments）-> 统一形态。 */
export function mapAddResult(raw) {
  return {
    added: Array.isArray(raw?.added) ? raw.added : [],
    existing: Array.isArray(raw?.existing) ? raw.existing : [],
    invalid: Array.isArray(raw?.invalid) ? raw.invalid : [],
    queued: num(raw?.queued) ?? 0,
  };
}