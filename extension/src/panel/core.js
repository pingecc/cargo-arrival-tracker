// 面板的共享底座：后端配置、扩展消息调用、Toast/对话框、事件总线与图标。
//
// 数据都来自后端；state.config 是「连哪个后端、用哪个令牌、哪些航司由插件查」。

import {
  backend, loadConfig, saveConfig, normalizeBaseUrl, originPatternOf, BackendError,
} from '../shared/backend-client.js';

export { backend, BackendError, normalizeBaseUrl, originPatternOf };

export const state = {
  page: 'dashboard',
  config: null,
  // 后端保存的插件配置 + 后端认定的「由插件接管」前缀（唯一事实来源）
  pluginSettings: { settings: {}, skipPrefixes: [] },
  filter: { query: '', status: 'all', sort: 'urgent', page: 1, pageSize: 20 },
  summary: null,
  list: null,
  airlines: [],
  engine: null,
  selection: new Set(),
  drawerAWB: null,
  // 面板里正在跑的插件查询，避免同一票重复点击
  pendingLocal: new Set(),
  progress: {},
  bootError: '',
};

// ---------------------------------------------------------------------------
// 后端保存的插件配置
// ---------------------------------------------------------------------------

export async function loadPluginSettings() {
  const raw = await runBackend((config) => backend.pluginSettings(config));
  state.pluginSettings = {
    settings: raw?.settings ?? {},
    skipPrefixes: Array.isArray(raw?.skip_prefixes) ? raw.skip_prefixes : [],
  };
  return state.pluginSettings;
}

export async function savePluginSettings(patch) {
  const raw = await runBackend((config) => backend.savePluginSettings(config, patch));
  state.pluginSettings = {
    settings: raw?.settings ?? {},
    skipPrefixes: Array.isArray(raw?.skip_prefixes) ? raw.skip_prefixes : [],
  };
  return state.pluginSettings;
}

export function pluginSetting(key, fallback) {
  const value = state.pluginSettings?.settings?.[key];
  if (value === undefined || value === null || value === '') return fallback;
  return value;
}

export function pluginNumber(key, fallback) {
  const parsed = Number(pluginSetting(key, fallback));
  return Number.isFinite(parsed) ? parsed : fallback;
}

export function pluginBool(key, fallback) {
  const value = pluginSetting(key, fallback ? 'true' : 'false');
  return value === true || value === 'true' || value === 1 || value === '1';
}

// ---------------------------------------------------------------------------
// 配置
// ---------------------------------------------------------------------------

export async function ensureConfig() {
  state.config = await loadConfig();
  return state.config;
}

/** 保存配置；如果后端地址变了，先申请对应域名的访问权限（必须在点击事件里调用）。 */
export async function updateConfig(patch) {
  const next = await saveConfig(patch);
  state.config = next;
  return next;
}

/**
 * 申请后端域名的 host 权限。
 *
 * 注意顺序：必须**先** call `permissions.request`，不能先 await `contains`
 * —— 一旦中间有 await，Chrome 会认为用户手势已经过期，直接返回 false。
 * http:// 站点在 manifest 里已经静态授权（局域网后端零弹窗），
 * https 后端才需要这里真正申请。
 */
export async function requestBackendPermission(baseUrl) {
  const pattern = originPatternOf(baseUrl);
  if (!pattern) return { granted: false, pattern: '', error: '后端地址不合法' };

  let granted = false;
  let requestError = '';
  try {
    granted = await chrome.permissions.request({ origins: [pattern] });
  } catch (error) {
    requestError = error?.message || String(error);
  }
  if (!granted) {
    granted = await chrome.permissions.contains({ origins: [pattern] }).catch(() => false);
  }
  return {
    granted,
    pattern,
    error: granted ? '' : (requestError || '浏览器没有授予该地址的访问权限'),
  };
}

/** 跑一个后端调用；401 / 连不上时统一抛给 app 处理（切到连接页）。 */
export async function runBackend(task) {
  if (!state.config?.baseUrl) {
    throw new BackendError('还没有配置后端地址', { status: 0 });
  }
  return task(state.config);
}

// ---------------------------------------------------------------------------
// 扩展内部消息（本地查询、配置、权限）
// ---------------------------------------------------------------------------

export async function call(type, payload, { timeout = 60000 } = {}) {
  const response = await Promise.race([
    chrome.runtime.sendMessage({ type, payload }),
    new Promise((_, reject) => {
      setTimeout(() => reject(new Error('后台响应超时（可能被浏览器休眠），请重试一次')), timeout);
    }),
  ]);
  if (!response) throw new Error('后台没有响应，请重新加载插件后重试');
  if (!response.ok) throw new Error(response.error || '后台处理失败');
  return response.data;
}

// ---------------------------------------------------------------------------
// 小工具
// ---------------------------------------------------------------------------

const ESCAPE_MAP = { '&': '&amp;', '<': '&lt;', '>': '&gt;', '"': '&quot;', "'": '&#39;' };

export function esc(value) {
  return String(value ?? '').replace(/[&<>"']/g, (char) => ESCAPE_MAP[char]);
}

/** 只允许 http(s) 链接进 DOM。 */
export function safeUrl(value, fallback = '') {
  try {
    const url = new URL(String(value));
    return url.protocol === 'http:' || url.protocol === 'https:' ? url.href : fallback;
  } catch {
    return fallback;
  }
}

export function icon(name, className = 'ico') {
  return `<svg class="${className}" aria-hidden="true"><use href="#i-${name}"></use></svg>`;
}

export function debounce(fn, delay = 250) {
  let timer = null;
  return (...args) => {
    clearTimeout(timer);
    timer = setTimeout(() => fn(...args), delay);
  };
}

// ---------------------------------------------------------------------------
// 事件总线
// ---------------------------------------------------------------------------

const listeners = new Map();

export function on(event, handler) {
  if (!listeners.has(event)) listeners.set(event, new Set());
  listeners.get(event).add(handler);
  return () => listeners.get(event)?.delete(handler);
}

export function emit(event, payload) {
  for (const handler of listeners.get(event) ?? []) {
    try {
      handler(payload);
    } catch (error) {
      console.error(`[panel] 事件 ${event} 处理失败`, error);
    }
  }
}

// ---------------------------------------------------------------------------
// 点击委托
// ---------------------------------------------------------------------------

export const actions = {};

export function registerActions(map) {
  Object.assign(actions, map);
}

// ---------------------------------------------------------------------------
// Toast
// ---------------------------------------------------------------------------

export function toast(message, tone = 'info', timeout = 3200) {
  const root = document.getElementById('toastRoot');
  if (!root) return;
  const node = document.createElement('div');
  node.className = `toast toast-${tone}`;
  node.innerHTML = `
    <span class="toast-dot"></span>
    <span class="toast-text">${esc(message)}</span>
    <button class="toast-close" type="button" aria-label="关闭">${icon('x')}</button>
  `;
  node.querySelector('.toast-close').addEventListener('click', () => node.remove());
  root.appendChild(node);
  setTimeout(() => {
    node.classList.add('leaving');
    setTimeout(() => node.remove(), 220);
  }, timeout);
}

// ---------------------------------------------------------------------------
// 对话框
// ---------------------------------------------------------------------------

let modalState = null;

export function openModal({ title, subtitle = '', body, footer = '', wide = false, onMount }) {
  closeModal();
  const root = document.getElementById('modalRoot');
  const overlay = document.createElement('div');
  overlay.className = 'modal-overlay';
  overlay.innerHTML = `
    <div class="modal ${wide ? 'modal-wide' : ''}" role="dialog" aria-modal="true">
      <header class="modal-head">
        <div>
          <h2>${esc(title)}</h2>
          ${subtitle ? `<p>${esc(subtitle)}</p>` : ''}
        </div>
        <button class="icon-btn" type="button" data-modal-close aria-label="关闭">${icon('x')}</button>
      </header>
      <div class="modal-body">${body}</div>
      ${footer ? `<footer class="modal-foot">${footer}</footer>` : ''}
    </div>
  `;
  root.replaceChildren(overlay);
  overlay.addEventListener('click', (event) => {
    if (event.target === overlay) closeModal();
  });
  overlay.querySelector('[data-modal-close]')?.addEventListener('click', () => closeModal());
  modalState = { overlay };
  onMount?.(overlay.querySelector('.modal-body'), overlay);
  return overlay;
}

export function closeModal() {
  document.getElementById('modalRoot')?.replaceChildren();
  modalState = null;
}

export function modalOpen() {
  return Boolean(modalState);
}

export function confirmDialog({ title, message, confirmText = '确定', cancelText = '取消', danger = false }) {
  return new Promise((resolve) => {
    openModal({
      title,
      body: `<p class="confirm-text">${esc(message)}</p>`,
      footer: `
        <button class="btn" type="button" data-confirm-cancel>${esc(cancelText)}</button>
        <button class="btn ${danger ? 'btn-danger' : 'btn-primary'}" type="button" data-confirm-ok>${esc(confirmText)}</button>
      `,
      onMount: (_body, overlay) => {
        overlay.querySelector('[data-confirm-cancel]').addEventListener('click', () => {
          closeModal();
          resolve(false);
        });
        overlay.querySelector('[data-confirm-ok]').addEventListener('click', () => {
          closeModal();
          resolve(true);
        });
      },
    });
  });
}