// 后端客户端：插件所有数据都走后端工作台接口，插件自己只负责「后端查不到的航司」。
//
// 面板与后台共用这份实现（都是扩展页 / Service Worker，可以直接用 fetch）。
// 后端地址与令牌存在 chrome.storage.local，换电脑/换房间只需要改这里。

export const CONFIG_KEY = 'backendConfig';

export const DEFAULT_CONFIG = {
  // 后端地址（Go 版默认监听 8771）
  baseUrl: 'http://127.0.0.1:8771',
  // 工作台令牌（后端设置了 WORKBENCH_TOKEN 时必填）
  token: '',
};

// 除「连哪个后端、用什么令牌」之外，其它可共享配置都存在后端，
// 见 GET/PUT /api/workbench/plugin-settings。

export class BackendError extends Error {
  constructor(message, { status = 0, detail = '' } = {}) {
    super(message);
    this.name = 'BackendError';
    this.status = status;
    this.detail = detail || message;
    this.unauthorized = status === 401;
    this.offline = status === 0;
  }
}

/** 统一成 scheme://host[:port]，去掉末尾斜杠与路径。 */
export function normalizeBaseUrl(raw) {
  const text = String(raw ?? '').trim();
  if (!text) return '';
  const withScheme = /^[a-z]+:\/\//i.test(text) ? text : `http://${text}`;
  try {
    const url = new URL(withScheme);
    if (url.protocol !== 'http:' && url.protocol !== 'https:') return '';
    // 必填项：拒绝「不是地址」这类会被 URL 当成 IDN 域名的输入
    const host = url.hostname;
    const looksLikeHost = host === 'localhost'
      || /^\d{1,3}(\.\d{1,3}){3}$/.test(host)
      || host.includes(':')
      || host.includes('.');
    if (!looksLikeHost) return '';
    return `${url.protocol}//${url.host}`;
  } catch {
    return '';
  }
}

/** 后端所在源（用于申请 host 权限）。 */
export function originPatternOf(baseUrl) {
  const normalized = normalizeBaseUrl(baseUrl);
  if (!normalized) return '';
  const url = new URL(normalized);
  return `${url.protocol}//${url.host}/*`;
}

export async function loadConfig() {
  const stored = await chrome.storage.local.get([CONFIG_KEY]);
  const saved = stored?.[CONFIG_KEY] ?? {};
  // 只保留连接信息；旧版本存过的其它字段一律忽略（已迁到后端）
  return {
    baseUrl: saved.baseUrl ?? DEFAULT_CONFIG.baseUrl,
    token: saved.token ?? DEFAULT_CONFIG.token,
  };
}

export async function saveConfig(patch) {
  const current = await loadConfig();
  const next = {
    baseUrl: patch?.baseUrl !== undefined ? (normalizeBaseUrl(patch.baseUrl) || String(patch.baseUrl).trim()) : current.baseUrl,
    token: patch?.token !== undefined ? String(patch.token) : current.token,
  };
  await chrome.storage.local.set({ [CONFIG_KEY]: next });
  return next;
}

function joinUrl(baseUrl, path) {
  const base = normalizeBaseUrl(baseUrl);
  return `${base}${path.startsWith('/') ? path : `/${path}`}`;
}

/**
 * 发一个后端请求。
 * @param {object} config loadConfig() 的结果
 * @param {string} path 以 / 开头的接口路径
 * @param {{method?: string, body?: any, form?: FormData, timeout?: number, raw?: boolean,
 *          signal?: AbortSignal, query?: Record<string, string|number|undefined>}} [options]
 */
export async function request(config, path, options = {}) {
  const {
    method = 'GET', body, form, timeout = 45000, raw = false, signal, query,
  } = options;

  const baseUrl = normalizeBaseUrl(config?.baseUrl);
  if (!baseUrl) throw new BackendError('还没有配置后端地址', { status: 0 });

  let target = joinUrl(baseUrl, path);
  if (query) {
    const params = new URLSearchParams();
    for (const [key, value] of Object.entries(query)) {
      if (value === undefined || value === null || value === '') continue;
      params.set(key, String(value));
    }
    const qs = params.toString();
    if (qs) target += `?${qs}`;
  }

  const headers = {};
  if (config.token) headers.Authorization = `Bearer ${config.token}`;
  let payload;
  if (form) {
    payload = form;
  } else if (body !== undefined) {
    headers['Content-Type'] = 'application/json';
    payload = JSON.stringify(body);
  }

  const controller = new AbortController();
  const timer = setTimeout(() => controller.abort(), timeout);
  if (signal) {
    if (signal.aborted) controller.abort();
    else signal.addEventListener('abort', () => controller.abort(), { once: true });
  }

  let response;
  try {
    response = await fetch(target, {
      method,
      headers,
      body: payload,
      signal: controller.signal,
      credentials: 'omit',
      cache: 'no-store',
    });
  } catch (error) {
    const reason = error?.name === 'AbortError'
      ? `请求超时（${Math.round(timeout / 1000)} 秒）`
      : (error?.message || String(error));
    throw new BackendError(`连不上后端（${baseUrl}）：${reason}`, { status: 0 });
  } finally {
    clearTimeout(timer);
  }

  if (raw) {
    if (!response.ok) {
      throw new BackendError(await readErrorText(response, response.status), { status: response.status });
    }
    return response;
  }

  if (!response.ok) {
    const message = await readErrorText(response, response.status);
    throw new BackendError(message, { status: response.status });
  }
  if (response.status === 204) return null;
  const text = await response.text();
  if (!text) return null;
  try {
    return JSON.parse(text);
  } catch {
    throw new BackendError('后端返回了非 JSON 内容（地址是不是填成了别的服务？）', {
      status: response.status, detail: text.slice(0, 200),
    });
  }
}

async function readErrorText(response, status) {
  const text = await response.text().catch(() => '');
  let detail = '';
  try {
    const payload = JSON.parse(text);
    detail = payload?.detail || payload?.error || '';
  } catch {
    detail = text.slice(0, 200);
  }
  if (status === 401) return '后端需要工作台令牌：请在设置里填写 WORKBENCH_TOKEN';
  if (status === 404) return detail || '接口不存在（后端版本太旧？）';
  return detail || `后端返回 HTTP ${status}`;
}

// ---------------------------------------------------------------------------
// 业务接口
// ---------------------------------------------------------------------------

export const backend = {
  health(config) {
    return request(config, '/api/health', { timeout: 8000 });
  },

  /** 后端实时查询（不需要先加入跟踪表）。 */
  query(config, awb) {
    return request(config, '/api/query', {
      method: 'POST',
      body: { awb },
      timeout: 300000,
    });
  },

  /** 插件配置：存在后端，多台机器/同事共用一份。 */
  pluginSettings(config) {
    return request(config, '/api/workbench/plugin-settings', { timeout: 15000 });
  },

  savePluginSettings(config, patch) {
    return request(config, '/api/workbench/plugin-settings', {
      method: 'PUT',
      body: patch,
      timeout: 15000,
    });
  },

  summary(config) {
    return request(config, '/api/workbench/summary', { timeout: 15000 });
  },

  list(config, filter = {}) {
    return request(config, '/api/workbench/shipments', {
      timeout: 20000,
      query: {
        q: filter.query ?? '',
        filter: filter.status ?? '',
        sort: filter.sort ?? '',
        page: filter.page ?? 1,
        page_size: filter.pageSize ?? 20,
      },
    });
  },

  get(config, awb) {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}`, { timeout: 15000 });
  },

  add(config, { awbs, note, source = 'extension', interval }) {
    return request(config, '/api/workbench/shipments', {
      method: 'POST',
      body: {
        awbs,
        note: note ?? '',
        source,
        ...(interval ? { poll_interval_minutes: interval } : {}),
      },
      timeout: 30000,
    });
  },

  patch(config, awb, patch) {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}`, {
      method: 'PATCH',
      body: patch,
      timeout: 15000,
    });
  },

  remove(config, awb) {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}`, {
      method: 'DELETE',
      timeout: 15000,
    });
  },

  removeMany(config, awbs) {
    return request(config, '/api/workbench/shipments/delete', {
      method: 'POST',
      body: { awbs },
      timeout: 30000,
    });
  },

  /** 让后端刷新（后端自己查）。插件接管的航司不会排队，见后端 TRACKING_SKIP_PREFIXES。 */
  refresh(config, awbs = []) {
    return request(config, '/api/workbench/refresh', {
      method: 'POST',
      body: awbs.length ? { awbs } : {},
      timeout: 20000,
    });
  },

  refreshOne(config, awb) {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}/refresh`, {
      method: 'POST',
      timeout: 15000,
    });
  },

  /** 插件查完回传结果（后端走同一套入库/分批/通知链路）。 */
  report(config, awb, report) {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}/report`, {
      method: 'POST',
      body: report,
      timeout: 60000,
    });
  },

  screenshot(config, awb) {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}/screenshot`, {
      method: 'POST',
      timeout: 180000,
    });
  },

  screenshotBytes(config, id) {
    return request(config, `/api/workbench/screenshots/${encodeURIComponent(id)}`, {
      raw: true,
      timeout: 30000,
    });
  },

  webhooks(config) {
    return request(config, '/api/workbench/webhooks', { timeout: 15000 });
  },

  createWebhook(config, payload) {
    return request(config, '/api/workbench/webhooks', {
      method: 'POST', body: payload, timeout: 15000,
    });
  },

  updateWebhook(config, id, patch) {
    return request(config, `/api/workbench/webhooks/${encodeURIComponent(id)}`, {
      method: 'PATCH', body: patch, timeout: 15000,
    });
  },

  deleteWebhook(config, id) {
    return request(config, `/api/workbench/webhooks/${encodeURIComponent(id)}`, {
      method: 'DELETE', timeout: 15000,
    });
  },

  testWebhook(config, id) {
    return request(config, `/api/workbench/webhooks/${encodeURIComponent(id)}/test`, {
      method: 'POST', timeout: 60000,
    });
  },

  notifications(config, { limit = 100, awb = '', status = '' } = {}) {
    return request(config, '/api/workbench/notifications', {
      timeout: 15000,
      query: { limit, awb, status },
    });
  },

  preview(config, awb, event = 'split') {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}/preview`, {
      method: 'POST', body: { event }, timeout: 15000,
    });
  },

  /** 手动（重新）发送企微通知；后端会用最新截图。 */
  notify(config, awb, event = 'split') {
    return request(config, `/api/workbench/shipments/${encodeURIComponent(awb)}/notify`, {
      method: 'POST', body: { event }, timeout: 20000,
    });
  },

  /** 后端解析 Excel/CSV（与 Web 工作台同一套规则）。 */
  async importFile(config, file) {
    const form = new FormData();
    form.append('file', file, file.name);
    return request(config, '/api/import', { method: 'POST', form, timeout: 60000 });
  },

  /** 导出当前筛选条件的 xlsx（返回 Blob）。 */
  async exportWorkbook(config, filter = {}) {
    const response = await request(config, '/api/workbench/shipments/export', {
      raw: true,
      timeout: 120000,
      query: { q: filter.query ?? '', filter: filter.status ?? '', sort: filter.sort ?? '' },
    });
    const blob = await response.blob();
    const disposition = response.headers.get('Content-Disposition') ?? '';
    const match = /filename="?([^";]+)"?/.exec(disposition);
    return { blob, filename: match?.[1] ?? `跟踪提单-${new Date().toISOString().slice(0, 10)}.xlsx` };
  },
};