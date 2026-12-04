// 扩展后台（MV3 Service Worker）：配置、本地查询队列、页面请求代理、面板入口。
//
// 数据都在后端：面板直接请求后端工作台接口。这里只做三件事：
//   1) 执行「后端查不到的航司」的浏览器查询（local-engine）；
//   2) 给页面里的适配器提供 HttpOnly Cookie 与跨域代发；
//   3) 定时把后端里该由插件查的票跑一遍。

import { AIRLINES, supportedAirlines } from './catalog.js';
import * as engine from './local-engine.js';
import * as tabs from './tabs.js';
import { loadConfig, saveConfig, backend, normalizeBaseUrl, originPatternOf } from '../shared/backend-client.js';

const PANEL_FILE = 'panel.html';

async function openPanel() {
  const url = chrome.runtime.getURL(PANEL_FILE);
  const existing = await chrome.tabs.query({ url });
  if (existing.length) {
    await chrome.tabs.update(existing[0].id, { active: true });
    await chrome.windows.update(existing[0].windowId, { focused: true });
    return existing[0];
  }
  const window = await chrome.windows.getLastFocused().catch(() => null);
  return chrome.tabs.create({ url, windowId: window?.id });
}

chrome.action.onClicked.addListener(() => { void openPanel(); });

chrome.runtime.onInstalled.addListener((details) => {
  if (details.reason === 'install') void openPanel();
});

function bytesToBase64(bytes) {
  let binary = '';
  const chunk = 0x8000;
  for (let index = 0; index < bytes.length; index += chunk) {
    binary += String.fromCharCode.apply(null, bytes.subarray(index, index + chunk));
  }
  return btoa(binary);
}

const handlers = {
  async ping() {
    return { ok: true, time: Date.now(), version: chrome.runtime.getManifest().version };
  },

  async 'config/get'() {
    return loadConfig();
  },

  async 'config/set'(payload) {
    return saveConfig(payload ?? {});
  },

  /** 测试后端连通性与令牌；顺便把后端地址加入 host 权限（需要面板先请求权限）。 */
  async 'backend/test'(payload) {
    const config = payload?.config ?? (await loadConfig());
    const health = await backend.health(config);
    const summary = await backend.summary(config).catch(() => null);
    return {
      ok: true,
      health,
      summary,
      airlines: supportedAirlines(),
      extensionAirlines: AIRLINES.length,
    };
  },

  async 'backend/permission'(payload) {
    const pattern = originPatternOf(payload?.baseUrl ?? '');
    if (!pattern) return { granted: false, error: '后端地址不合法' };
    const granted = await chrome.permissions.contains({ origins: [pattern] }).catch(() => false);
    return { granted, pattern };
  },

  async 'local/query'(payload) {
    return engine.queryOne(payload?.awb ?? '');
  },

  async 'local/status'() {
    return engine.status();
  },

  async 'local/closeTabs'() {
    await tabs.closeAllTabs();
    return { ok: true };
  },

  async 'airlines/list'() {
    return supportedAirlines();
  },

  /** 页面里的适配器读 HttpOnly Cookie（document.cookie 读不到）。 */
  async 'cookies/get'(payload, sender) {
    const url = payload?.url || (sender?.tab?.url ?? '');
    if (!url) return { cookies: {} };
    const cookies = await chrome.cookies.getAll({ url }).catch(() => []);
    return { cookies: Object.fromEntries(cookies.map((cookie) => [cookie.name, cookie.value])) };
  },

  /** 页面跨域请求被 CORS 拦下时，由后台代发（后台有 host 权限，不受页面 CORS 约束）。 */
  async 'http/proxy'(payload) {
    const url = String(payload?.url ?? '');
    const parsed = (() => { try { return new URL(url); } catch { return null; } })();
    if (!parsed || (parsed.protocol !== 'https:' && parsed.protocol !== 'http:')) {
      throw new Error('只允许代发 http(s) 请求');
    }
    const allowed = await chrome.permissions.contains({ origins: [`${parsed.protocol}//${parsed.host}/*`] })
      .catch(() => false);
    if (!allowed) throw new Error(`没有该站点的访问权限：${parsed.host}`);

    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(), Number(payload?.timeout) || 30000);
    try {
      const response = await fetch(url, {
        method: payload?.method || 'GET',
        headers: payload?.headers || {},
        body: payload?.body ?? undefined,
        credentials: 'include',
        redirect: 'follow',
        signal: controller.signal,
      });
      const buffer = new Uint8Array(await response.arrayBuffer());
      return { status: response.status, url: response.url || url, base64: bytesToBase64(buffer) };
    } finally {
      clearTimeout(timer);
    }
  },

  async 'support/info'() {
    const config = await loadConfig();
    return {
      panel: chrome.runtime.getURL(PANEL_FILE),
      airlines: AIRLINES.length,
      config,
      tabs: engine.status(),
    };
  },
};

chrome.runtime.onMessage.addListener((message, sender, sendResponse) => {
  const { type, payload } = message ?? {};

  if (type === 'page/progress') {
    const awb = payload?.awb;
    if (awb) {
      engine.noteProgress(awb, payload.message, payload.level);
      if (payload.level === 'human' && sender?.tab?.id) {
        void tabs.focusTab(sender.tab.id);
        try {
          chrome.runtime.sendMessage({
            type: 'event', event: 'human', payload: { awb, message: payload.message },
          }).catch(() => {});
        } catch {
          /* ignore */
        }
      }
    }
    return false;
  }

  const handler = handlers[type];
  if (!handler) {
    sendResponse({ ok: false, error: `未知消息类型：${type}` });
    return false;
  }

  Promise.resolve()
    .then(() => handler(payload, sender))
    .then((result) => sendResponse({ ok: true, data: result }))
    .catch((error) => {
      console.error(`[arrivaltracker] ${type} 处理失败`, error);
      sendResponse({ ok: false, error: error?.message || String(error) });
    });
  return true;
});

// 迁移：旧版本把数据存在本地，这里留个提示位（不删除，避免误伤）
void (async () => {
  const stored = await chrome.storage.local.get(['shipments']);
  if (stored?.shipments && Object.keys(stored.shipments).length) {
    console.info('[arrivaltracker] 检测到旧版本地数据 %d 条；新版本以后端为准，可在面板设置里导出后清空。',
      Object.keys(stored.shipments).length);
  }
  void normalizeBaseUrl((await loadConfig()).baseUrl);
})();