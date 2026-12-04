// 面板启动：连接后端、外壳、路由、点击委托、后台事件与自动刷新。

import {
  state, call, ensureConfig, updateConfig, requestBackendPermission, runBackend,
  backend, BackendError, icon, esc, toast, on, emit, actions, registerActions,
  debounce, closeModal, normalizeBaseUrl, loadPluginSettings, pluginNumber,
} from './core.js';
import { mapSummary } from './model.js';
import * as dashboard from './dashboard.js';
import * as queryPage from './query.js';
import * as notifyPage from './notify.js';
import * as settingsPage from './settings.js';

const PAGES = {
  dashboard,
  query: queryPage,
  notify: notifyPage,
  settings: settingsPage,
};

let current = null;
let refreshing = false;
let pendingRefresh = false;
let refreshTimer = null;

// ---------------------------------------------------------------------------
// 连接后端
// ---------------------------------------------------------------------------

function setupHost() {
  let host = document.getElementById('setupRoot');
  if (!host) {
    host = document.createElement('div');
    host.id = 'setupRoot';
    document.body.appendChild(host);
  }
  return host;
}

function renderSetup(error = '', draft = null) {
  document.querySelector('.app').hidden = true;
  const config = state.config ?? {};
  const baseUrl = draft?.baseUrl ?? config.baseUrl ?? 'http://127.0.0.1:8771';
  const token = draft?.token ?? config.token ?? '';
  const permissionProblem = /访问权限|权限/.test(error);
  const host = setupHost();
  host.hidden = false;
  host.innerHTML = `
    <div class="setup">
      <aside class="setup-aside">
        <div class="setup-brand">
          <span class="brand-logo">${icon('plane')}</span>
          <div>
            <h1>清关落地 · 提单查询插件</h1>
            <p>连接后端工作台</p>
          </div>
        </div>
        <div class="setup-points">
          <div class="setup-point">数据存在后端，同事之间共用一张跟踪表</div>
          <div class="setup-point">后端查不到的航司（验证码 / 滑块 / 风控），插件在浏览器里补查并回传</div>
          <div class="setup-point">企微推送、截图、导出仍由后端统一处理</div>
        </div>
        <div class="setup-foot">后端默认 http://127.0.0.1:8771；局域网填 http://&lt;服务器IP&gt;:8771</div>
      </aside>
      <main class="setup-main">
        <div class="setup-card">
          <h2>连接后端</h2>
          <p class="muted">填后端地址；如果后端设置了 <span class="mono">WORKBENCH_TOKEN</span>，把令牌也填上。</p>
          ${error ? `<div class="setup-error">${esc(error)}</div>` : ''}
          <div class="form-row">
            <label for="setupUrl">后端地址</label>
            <input class="input" id="setupUrl" placeholder="http://127.0.0.1:8771"
                   value="${esc(baseUrl)}" autocomplete="off">
          </div>
          <div class="form-row">
            <label for="setupToken">工作台令牌（没有设置就留空）</label>
            <input class="input" id="setupToken" type="password" placeholder="WORKBENCH_TOKEN"
                   value="${esc(token)}" autocomplete="off">
          </div>
          <button class="btn btn-primary setup-submit" type="button" data-action="setup-connect">
            ${icon('check')}连接并保存
          </button>
          <p class="form-hint" id="setupHint">
            ${permissionProblem
              ? '浏览器没给这个地址授权。http 局域网地址已默认授权，直接重试即可；https 地址会弹一次权限确认，请点「允许」。'
              : 'http 局域网地址已默认授权；https 后端首次连接会弹一次权限确认。'}
          </p>
          ${permissionProblem ? `
            <p class="form-hint" style="margin-top:8px">
              仍然不行的话：打开 <span class="mono">chrome://extensions</span> → 找到本插件 → 点「刷新」，
              然后<strong>重新打开这个面板</strong>再点「连接并保存」。
            </p>` : ''}
        </div>
      </main>
    </div>
  `;
  host.querySelector('#setupUrl')?.focus();
  emit('setup-shown');
}

function hideSetup() {
  document.getElementById('setupRoot')?.remove();
  document.querySelector('.app').hidden = false;
}

async function connectBackend({ silent = false } = {}) {
  const host = setupHost();
  const urlInput = host.querySelector('#setupUrl');
  const tokenInput = host.querySelector('#setupToken');
  const hint = host.querySelector('#setupHint');
  const button = host.querySelector('[data-action="setup-connect"]');

  const rawUrl = urlInput?.value ?? '';
  const token = (tokenInput?.value ?? '').trim();
  const baseUrl = normalizeBaseUrl(rawUrl);
  if (!baseUrl) {
    if (hint) hint.textContent = '后端地址不合法，示例：http://127.0.0.1:8771';
    return;
  }
  if (button) button.disabled = true;
  if (hint) hint.textContent = '正在申请访问权限…';

  try {
    const permission = await requestBackendPermission(baseUrl);
    if (!permission.granted) {
      throw new Error(permission.error
        ? `没有获得 ${permission.pattern} 的访问权限：${permission.error}`
        : `没有获得 ${permission.pattern} 的访问权限，无法连接后端`);
    }
    state.config = await updateConfig({ baseUrl, token });
    if (hint) hint.textContent = '正在连接后端…';
    const health = await backend.health(state.config);
    if (!health?.ok) throw new Error('后端健康检查失败');

    hideSetup();
    if (!silent) toast(`已连接 ${baseUrl}`, 'ok');
    await startShell();
  } catch (error) {
    const message = error.message || String(error);
    renderSetup(message, { baseUrl: rawUrl.trim() || baseUrl, token });
    const nextHint = setupHost().querySelector('#setupHint');
    if (nextHint) {
      if (/权限/.test(message)) {
        nextHint.textContent = 'http 局域网地址已默认授权，直接重试；https 地址会弹权限确认，请点「允许」。';
      } else if (/连不上后端/.test(message)) {
        nextHint.innerHTML = '确认后端已启动、端口对；如果后端设置了 <span class="mono">CORS_ORIGINS</span>，'
          + `需要把 <span class="mono">${esc(chrome.runtime.getURL('').replace(/\/$/, ''))}</span> 加进去。`;
      } else {
        nextHint.textContent = '检查后端是否已启动、地址和令牌是否正确。';
      }
    }
  } finally {
    const nextButton = setupHost().querySelector('[data-action="setup-connect"]');
    if (nextButton) nextButton.disabled = false;
  }
}

// ---------------------------------------------------------------------------
// 上下文（后端统计 / 航司目录 / 本地队列）
// ---------------------------------------------------------------------------

export async function refreshContext() {
  const [summary, airlines, engine, plugin] = await Promise.all([
    runBackend((config) => backend.summary(config)).catch(() => null),
    call('airlines/list').catch(() => []),
    call('local/status').catch(() => null),
    loadPluginSettings().catch(() => null),
  ]);
  state.summary = summary ? mapSummary(summary) : null;
  state.airlines = airlines;
  state.engine = engine;
  if (!plugin) {
    // 后端暂时读不到配置时不要沿用旧名单，避免把不该插件查的票交给插件
    state.pluginSettings = { settings: {}, skipPrefixes: [] };
  }
  renderEngineCard();
}

function renderEngineCard() {
  const card = document.getElementById('engineCard');
  if (!card || !state.summary) return;
  const counts = state.summary.counts;
  const runningLocal = state.engine?.running?.length ?? 0;
  const dotClass = runningLocal > 0 ? 'dot-busy' : 'dot-ok';
  const statusText = runningLocal > 0 ? `插件查询中 ${runningLocal}` : '已连接后端';
  const baseUrl = (state.config?.baseUrl ?? '').replace(/^https?:\/\//, '');
  card.title = `${baseUrl} · 在跟 ${counts.active} · 已落地 ${counts.landed}`;
  card.innerHTML = `<span class="dot ${dotClass}"></span><span>${esc(statusText)}</span>`;
}

// ---------------------------------------------------------------------------
// 路由
// ---------------------------------------------------------------------------

export async function navigate(page) {
  if (!PAGES[page]) page = 'dashboard';
  state.page = page;
  current = PAGES[page];

  for (const button of document.querySelectorAll('.nav-item')) {
    button.classList.toggle('is-active', button.dataset.page === page);
  }

  const meta = current.meta ? current.meta() : { title: page, subtitle: '' };
  document.getElementById('pageTitle').textContent = meta.title;
  document.getElementById('pageSubtitle').textContent = meta.subtitle || '';
  document.getElementById('topActions').innerHTML = current.actions ? current.actions() : '';

  const host = document.getElementById('content');
  // 工作台用「卡片撑满 + 表格内部滚动」的布局；其它页面正常滚动
  host.className = page === 'dashboard' ? 'content content--fill' : 'content';
  host.innerHTML = '<div class="boot"><span class="spinner spinner-lg"></span><p>正在加载…</p></div>';
  try {
    await current.mount(host);
  } catch (error) {
    handleBackendError(error);
    host.innerHTML = `
      <div class="empty">
        <span class="empty-icon">${icon('alert')}</span>
        <h3>加载失败</h3>
        <p>${esc(error.message)}</p>
        <div class="btn-row">
          <button class="btn" type="button" data-action="reload-page">重试</button>
          <button class="btn" type="button" data-action="open-setup">检查后端连接</button>
        </div>
      </div>`;
  }
  if (location.hash !== `#/${page}`) history.replaceState(null, '', `#/${page}`);
}

// ---------------------------------------------------------------------------
// 刷新
// ---------------------------------------------------------------------------

export async function refreshAll({ silent = false } = {}) {
  if (refreshing) {
    pendingRefresh = true;
    return;
  }
  refreshing = true;
  try {
    await refreshContext();
    if (current?.refresh) await current.refresh({ silent });
    renderTopActions();
  } finally {
    refreshing = false;
    if (pendingRefresh) {
      pendingRefresh = false;
      setTimeout(() => { void refreshAll({ silent: true }); }, 120);
    }
  }
}

const scheduleRefresh = debounce(() => { void refreshAll({ silent: true }); }, 500);

function renderTopActions() {
  if (!current?.actions) return;
  const html = current.actions();
  const host = document.getElementById('topActions');
  if (host.innerHTML !== html) host.innerHTML = html;
}

function handleBackendError(error) {
  if (error instanceof BackendError && (error.unauthorized || error.offline)) {
    state.bootError = error.message;
    if (state.config?.baseUrl) renderSetup(error.message);
  }
}

// ---------------------------------------------------------------------------
// 事件
// ---------------------------------------------------------------------------

function setupDelegation() {
  document.addEventListener('click', async (event) => {
    const element = event.target.closest?.('[data-action]');
    if (!element) return;
    const name = element.dataset.action;
    if (name === 'nav') {
      event.preventDefault();
      await navigate(element.dataset.page);
      return;
    }
    if (name === 'setup-connect') {
      event.preventDefault();
      await connectBackend();
      return;
    }
    if (name === 'open-setup') {
      event.preventDefault();
      renderSetup(state.bootError || '');
      return;
    }
    const handler = actions[name];
    if (!handler) return;
    event.preventDefault();
    event.stopPropagation();
    try {
      await handler(element, event);
    } catch (error) {
      // 业务失败（查询失败、未配置航司等）已经用 toast 展示，控制台只留警告
      console.warn(`[panel] 动作 ${name} 未完成：${error?.message || error}`);
      handleBackendError(error);
      toast(error.message || '操作失败', 'danger');
    }
  });

  document.addEventListener('change', async (event) => {
    const element = event.target.closest?.('[data-change-action]');
    if (!element) return;
    const handler = actions[element.dataset.changeAction];
    if (!handler) return;
    try {
      await handler(element, event);
    } catch (error) {
      handleBackendError(error);
      toast(error.message || '操作失败', 'danger');
    }
  });

  document.addEventListener('input', (event) => {
    const element = event.target.closest?.('[data-input-action]');
    if (!element) return;
    const handler = actions[element.dataset.inputAction];
    if (handler) handler(element, event);
  });

  document.addEventListener('keydown', (event) => {
    if (event.key === 'Escape') {
      closeModal();
      emit('escape');
      return;
    }
    if ((event.ctrlKey || event.metaKey) && event.key.toLowerCase() === 'k') {
      event.preventDefault();
      document.getElementById('searchInput')?.focus();
      return;
    }
    if (event.altKey && /^[1-4]$/.test(event.key)) {
      event.preventDefault();
      void navigate(['dashboard', 'query', 'notify', 'settings'][Number(event.key) - 1]);
    }
  });
}

function setupBackgroundEvents() {
  chrome.runtime.onMessage.addListener((message) => {
    if (message?.type !== 'event') return;
    const { event, payload } = message;
    if (event === 'human') {
      toast(payload?.message || '需要你在查询窗口里完成验证', 'warn', 8000);
      return;
    }
    if (event === 'progress') {
      if (payload?.awb) state.progress[payload.awb] = payload;
      emit('progress', payload);
      return;
    }
    if (event === 'result' && payload && !payload.ok) {
      toast(`${payload.awb} 查询失败：${payload.error || '未知原因'}`, 'danger', 5000);
    }
    if (event === 'queue') {
      void refreshContext();
      return;
    }
    scheduleRefresh();
  });
}

// ---------------------------------------------------------------------------
// 启动
// ---------------------------------------------------------------------------

async function startShell() {
  await refreshAll({ silent: true });
  const initial = (location.hash || '#/dashboard').replace(/^#\/?/, '') || 'dashboard';
  await navigate(PAGES[initial] ? initial : 'dashboard');

  if (refreshTimer) clearInterval(refreshTimer);
  const seconds = Math.max(5, pluginNumber('panelRefreshSeconds', 15));
  refreshTimer = setInterval(() => {
    if (document.visibilityState === 'visible'
      && !document.getElementById('modalRoot')?.children.length
      && !document.querySelector('.app')?.hidden) {
      void refreshAll({ silent: true });
    }
  }, seconds * 1000);
}

async function boot() {
  registerActions({
    'reload-page': async () => {
      await refreshAll({ silent: false });
      await navigate(state.page);
    },
    'refresh-all': async () => {
      await runBackend((config) => backend.refresh(config, []))
        .then((result) => toast(result?.queued ? `后端已排队 ${result.queued} 条` : '后端没有可刷新的提单', 'ok'))
        .catch((error) => toast(error.message, 'danger'));
      setTimeout(() => { void refreshAll({ silent: true }); }, 1500);
    },
    'open-setup': async () => renderSetup(state.bootError || ''),
  });

  setupDelegation();
  setupBackgroundEvents();

  // 页面内数据变更（新增 / 导入 / 设置）触发统一刷新
  on('data-changed', () => { void refreshAll({ silent: true }); });
  on('backend-changed', () => { void refreshAll({ silent: true }); });

  await ensureConfig();
  if (!state.config?.baseUrl) {
    renderSetup();
    return;
  }
  try {
    await backend.health(state.config);
    hideSetup();
    await startShell();
  } catch (error) {
    renderSetup(error.message || String(error));
  }
}

window.addEventListener('hashchange', () => {
  if (document.querySelector('.app')?.hidden) return;
  const page = (location.hash || '#/dashboard').replace(/^#\/?/, '') || 'dashboard';
  if (page !== state.page && PAGES[page]) void navigate(page);
});

void boot();

// 兜底：除了内容区/表格/抽屉，任何外层容器都不该被滚动。
// 点击靠下的控件时，浏览器可能为聚焦元素做 scrollIntoView，把 .app 或根元素滚一点，
// 界面就被顶上去、底部露出空白；这里立刻纠回来。
function resetOuterScroll() {
  if (window.scrollY !== 0) window.scrollTo(0, 0);
  const app = document.querySelector('.app');
  if (app && app.scrollTop !== 0) app.scrollTop = 0;
  const setup = document.querySelector('.setup');
  if (setup && setup.scrollTop !== 0) setup.scrollTop = 0;
}
window.addEventListener('scroll', resetOuterScroll, { passive: true, capture: true });
document.addEventListener('focusin', () => setTimeout(resetOuterScroll, 0), true);